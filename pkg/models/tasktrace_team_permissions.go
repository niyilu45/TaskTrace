// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/user"
	"code.vikunja.io/api/pkg/web"

	"xorm.io/xorm"
)

const taskTraceTeamOutstandingPermissionSeparator = "/outstanding/"

type TaskTraceTeamMemberPermission struct {
	Username string `json:"username" doc:"The Windows username of this collaboration member."`
	Read     bool   `json:"read" doc:"Whether this member may read the shared task or outstanding item."`
	Write    bool   `json:"write" doc:"Whether this member may modify the shared task or outstanding item. Write access always includes read access."`
	Owner    bool   `json:"owner" readOnly:"true" doc:"Whether this member owns this shared item. Owners always have read and write access."`
	Assignee bool   `json:"assignee" readOnly:"true" doc:"Whether this member is assigned to complete this task. Assignees always have read and write access."`
}

type TaskTraceTeamPermissionTarget struct {
	NodeID        string                          `json:"node_id" readOnly:"true" doc:"The stable shared node id for this task."`
	TaskID        int64                           `json:"task_id" readOnly:"true" doc:"The local task id represented by this permission target."`
	OutstandingID string                          `json:"outstanding_id,omitempty" readOnly:"true" doc:"The stable outstanding-item id when this target represents an outstanding item."`
	Kind          string                          `json:"kind" readOnly:"true" enum:"task,outstanding" doc:"Whether this permission target is a task or an outstanding item."`
	Title         string                          `json:"title" readOnly:"true" doc:"The local display title for this permission target."`
	CanManage     bool                            `json:"can_manage" readOnly:"true" doc:"Whether the current user may configure this target's member permissions."`
	Permissions   []TaskTraceTeamMemberPermission `json:"permissions" readOnly:"true" doc:"The effective member permissions and protected owner or assignee roles."`
}

type TaskTraceTeamPermissionUpdate struct {
	Username string `json:"username" minLength:"1" doc:"The Windows username to configure."`
	Read     bool   `json:"read" doc:"Whether this member may read the target."`
	Write    bool   `json:"write" doc:"Whether this member may modify the target. Write access also enables read access."`
}

type TaskTraceTeamPermissionsRequest struct {
	CreateShare   bool                            `json:"-"`
	Elevate       bool                            `json:"-"`
	ShareID       string                          `json:"share_id" minLength:"1" doc:"The collaboration share to update."`
	TaskID        int64                           `json:"task_id" minimum:"1" doc:"The local task whose permissions are being updated."`
	OutstandingID string                          `json:"outstanding_id,omitempty" doc:"The outstanding-item id to update. Leave empty to update the task itself."`
	Permissions   []TaskTraceTeamPermissionUpdate `json:"permissions,omitempty" doc:"The complete set of editable member read and write choices."`
	Assignees     *[]string                       `json:"assignees,omitempty" doc:"When supplied for a task, replaces the collaboration members assigned to complete it."`
}

func taskTraceTeamPermissionKey(nodeID, outstandingID string) string {
	if outstandingID == "" {
		return nodeID
	}
	return nodeID + taskTraceTeamOutstandingPermissionSeparator + outstandingID
}

func taskTraceTeamPermissionOwner(permissions []TaskTraceTeamMemberPermission, fallback string) string {
	for _, permission := range permissions {
		if permission.Owner {
			return permission.Username
		}
	}
	return fallback
}

func taskTraceTeamPermissionAssignees(permissions []TaskTraceTeamMemberPermission) []string {
	result := []string{}
	for _, permission := range permissions {
		if permission.Assignee {
			result = append(result, permission.Username)
		}
	}
	return result
}

func taskTraceTeamPermissionMap(permissions []TaskTraceTeamMemberPermission) map[string]TaskTraceTeamMemberPermission {
	result := make(map[string]TaskTraceTeamMemberPermission, len(permissions))
	for _, permission := range permissions {
		if username := taskTraceTeamMembershipName(permission.Username); username != "" {
			permission.Username = username
			if permission.Write {
				permission.Read = true
			}
			result[strings.ToLower(username)] = permission
		}
	}
	return result
}

func taskTraceTeamContainsMember(members []string, username string) bool {
	for _, member := range members {
		if taskTraceTeamMembersEqual(member, username) {
			return true
		}
	}
	return false
}

func taskTraceTeamNormalizePermissions(members []string, owner string, assignees []string, inherited []TaskTraceTeamMemberPermission) []TaskTraceTeamMemberPermission {
	values := taskTraceTeamPermissionMap(inherited)
	owner = taskTraceTeamMembershipName(owner)
	assigneeSet := map[string]bool{}
	for _, assignee := range assignees {
		if normalized := taskTraceTeamMembershipName(assignee); normalized != "" {
			assigneeSet[strings.ToLower(normalized)] = true
		}
	}
	allMembers := taskTraceTeamNormalizeMembers(append(append([]string{}, members...), assignees...), owner)
	result := make([]TaskTraceTeamMemberPermission, 0, len(allMembers))
	for _, member := range allMembers {
		key := strings.ToLower(member)
		permission, exists := values[key]
		if !exists {
			permission = TaskTraceTeamMemberPermission{Username: member, Read: true}
		}
		permission.Username = member
		permission.Owner = owner != "" && strings.EqualFold(member, owner)
		permission.Assignee = assigneeSet[key]
		if permission.Owner || permission.Assignee {
			permission.Read = true
			permission.Write = true
		} else if permission.Write {
			permission.Read = true
		}
		result = append(result, permission)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Owner != result[j].Owner {
			return result[i].Owner
		}
		if result[i].Assignee != result[j].Assignee {
			return result[i].Assignee
		}
		return strings.ToLower(result[i].Username) < strings.ToLower(result[j].Username)
	})
	return result
}

func taskTraceTeamCan(manifest *TaskTraceTeamManifest, nodeID, outstandingID, username string, write bool) bool {
	if manifest == nil || nodeID == "" || username == "" {
		return false
	}
	// The collaboration owner is an immutable read-write role. A stale or
	// partially written permission list must never downgrade the owner.
	if taskTraceTeamMembersEqual(manifest.Owner, username) {
		return true
	}
	key := taskTraceTeamPermissionKey(nodeID, outstandingID)
	permissions := manifest.Permissions[key]
	if len(permissions) == 0 && outstandingID != "" {
		permissions = manifest.Permissions[nodeID]
	}
	if len(permissions) == 0 {
		for _, member := range manifest.Members {
			if taskTraceTeamMembersEqual(member, username) {
				if taskTraceTeamMembersEqual(manifest.Owner, username) {
					return true
				}
				return !write
			}
		}
		return false
	}
	for _, permission := range permissions {
		if taskTraceTeamMembersEqual(permission.Username, username) {
			if write {
				return permission.Write
			}
			return permission.Read || permission.Write
		}
	}
	return false
}

// taskTraceTeamCanWriteLocalTask checks the shared manifest on every write.
// The state and manifest files are atomically replaced, so this read must not
// wait on taskTraceTeamMu: collaboration sync may be blocked on a slow network
// share, and ordinary task saves still need a bounded permission decision.
func taskTraceTeamCanWriteLocalTask(a web.Auth, taskID int64, sessions ...*xorm.Session) (bool, error) {
	return taskTraceTeamCheckLocalWrite(a, taskID, nil, sessions...)
}

// Capture the item rules from the very same manifest as the task decision.
// Do not cache these between requests: a member may be granted or lose access
// while an editor remains open.
type taskTraceTeamWriteAccess struct {
	actor         string
	shared        bool
	owner         bool
	readOnly      map[string]bool
	writableItems map[string]bool
}

// Read only the authorization fields. Completion files, accepted fields and
// potentially large histories in Base are not needed to check a local write.
func taskTraceTeamReadWriteAccess(binding *TaskTraceTeamBinding, actor string, manifest *TaskTraceTeamManifest) (bool, error) {
	var rules struct {
		ShareID     string                                     `json:"share_id"`
		RootNode    string                                     `json:"root_node"`
		Owner       string                                     `json:"owner"`
		Members     []string                                   `json:"members"`
		Permissions map[string][]TaskTraceTeamMemberPermission `json:"permissions"`
		TokenHash   string                                     `json:"token_hash"`
	}
	path := filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "manifest.json")
	if err := taskTraceTeamReadJSON(path, &rules); err != nil {
		var busy ErrTaskTraceTeamFileBusy
		if errors.As(err, &busy) {
			return false, fmt.Errorf("read collaboration permissions: %w", err)
		}
		return false, ErrTaskTraceTeamUnavailable{cause: err}
	}
	if rules.ShareID != binding.ShareID ||
		(binding.Secret != "" && rules.TokenHash != taskTraceTeamTokenHash(binding.Secret)) ||
		!taskTraceTeamContainsMember(rules.Members, actor) {
		return false, nil
	}
	manifest.RootNode, manifest.Owner = rules.RootNode, rules.Owner
	manifest.Members, manifest.Permissions = rules.Members, rules.Permissions
	return true, nil
}

// Prefer a task's own binding over its local placement. A newly added task
// may only be discoverable through a mapped ancestor.
func taskTraceTeamDirectBinding(bindings []TaskTraceTeamBinding, taskID int64) (*TaskTraceTeamBinding, string) {
	for i := range bindings {
		candidate := &bindings[i]
		node := taskTraceTeamNodeForTask(candidate, taskID)
		if node != "" || taskID == candidate.RootTaskID {
			return candidate, node
		}
	}
	return nil, ""
}

func taskTraceTeamCheckLocalWrite(a web.Auth, taskID int64, access *taskTraceTeamWriteAccess, sessions ...*xorm.Session) (bool, error) {
	if !taskTraceTeamEnabled() {
		return true, nil
	}
	u, err := user.GetFromAuth(a)
	if err != nil {
		return false, err
	}
	state, err := taskTraceTeamLoadState()
	if err != nil {
		return false, err
	}
	if len(state.Bindings) == 0 {
		return true, nil
	}
	var s *xorm.Session
	if len(sessions) > 0 {
		s = sessions[0]
	}
	if s == nil {
		s = db.NewReadSession()
		defer s.Close()
	}

	return state.canWriteTaskPath(s, taskID, u.Username, access)
}

func (state *taskTraceTeamState) canWriteTaskPath(s *xorm.Session, taskID int64, username string, access *taskTraceTeamWriteAccess) (bool, error) {
	var binding *TaskTraceTeamBinding
	var manifest TaskTraceTeamManifest
	visited := make(map[int64]bool, MaxTaskHierarchyDepth)
	for level := 0; level < MaxTaskHierarchyDepth; level++ {
		if visited[taskID] {
			return false, nil
		}
		visited[taskID] = true

		var nodeID string
		if binding == nil {
			binding, nodeID = taskTraceTeamDirectBinding(state.Bindings, taskID)
			if binding != nil {
				// The local binding continues to grant the owner's access
				// while the network share is reconnecting.
				owner := taskTraceTeamMembersEqual(binding.Owner, username)
				if access != nil && level == 0 {
					access.actor = username
					access.shared = true
					access.owner = owner
				}
				if owner {
					return true, nil
				}
				member, err := taskTraceTeamReadWriteAccess(binding, username, &manifest)
				if err != nil || !member {
					return false, err
				}
				if access != nil && level == 0 {
					if nodeID == "" && taskID == binding.RootTaskID {
						nodeID = manifest.RootNode
					}
					access.collectItemRules(&manifest, nodeID, username)
				}
			}
		} else {
			nodeID = taskTraceTeamNodeForTask(binding, taskID)
		}
		if binding != nil && taskID == binding.RootTaskID {
			if nodeID == "" {
				nodeID = manifest.RootNode
			}
			return taskTraceTeamCan(&manifest, nodeID, "", username, true), nil
		}
		if _, explicit := manifest.Permissions[nodeID]; nodeID != "" && explicit {
			return taskTraceTeamCan(&manifest, nodeID, "", username, true), nil
		}

		var parents []taskTraceTeamPermissionParentRow
		if err := taskTraceTeamPermissionParents(s).Where("t.id = ?", taskID).Limit(2).Find(&parents); err != nil {
			return false, err
		}
		if len(parents) == 0 {
			return false, nil
		}
		if parents[0].SharedParentID != nil {
			// Moving an imported task records its shared parent separately
			// from the placement that is visible only on this device.
			if *parents[0].SharedParentID == 0 {
				return binding == nil, nil
			}
			taskID = *parents[0].SharedParentID
			continue
		}
		if len(parents) != 1 {
			if binding != nil {
				return false, nil
			}
			return taskTraceTeamUnsharedParentPaths(s, taskID, state.Bindings, MaxTaskHierarchyDepth-level)
		}
		taskID = parents[0].LocalParentID
		if taskID == 0 {
			return binding == nil, nil
		}
	}
	return false, nil
}

type taskTraceTeamPermissionParentRow struct {
	TaskID         int64
	SharedParentID *int64
	LocalParentID  int64
}

func taskTraceTeamPermissionParents(s *xorm.Session) *xorm.Session {
	return s.Table("tasks").Alias("t").
		Select("t.id AS task_id, t.task_trace_shared_parent_id AS shared_parent_id, COALESCE(r.other_task_id, 0) AS local_parent_id").
		Join("LEFT", []string{"task_relations", "r"}, "r.task_id = t.id AND r.relation_kind = ?", RelationKindParenttask)
}

// Older databases can have several local parents. Preserve ordinary project
// permissions only when no branch can reach an active collaboration binding.
func taskTraceTeamUnsharedParentPaths(s *xorm.Session, taskID int64, bindings []TaskTraceTeamBinding, levels int) (bool, error) {
	shared := make(map[int64]bool)
	for _, binding := range bindings {
		shared[binding.RootTaskID] = true
		for _, id := range binding.NodeTasks {
			shared[id] = true
		}
	}
	seen := map[int64]bool{taskID: true}
	pending := []int64{taskID}
	for depth := 0; depth < levels && len(pending) > 0; depth++ {
		for _, id := range pending {
			if shared[id] {
				return false, nil
			}
		}
		var parents []taskTraceTeamPermissionParentRow
		if err := taskTraceTeamPermissionParents(s).In("t.id", pending).Find(&parents); err != nil {
			return false, err
		}
		pending = pending[:0]
		for _, row := range parents {
			id := row.LocalParentID
			if row.SharedParentID != nil {
				id = *row.SharedParentID
			}
			if id != 0 && !seen[id] {
				seen[id] = true
				pending = append(pending, id)
			}
		}
	}
	return len(pending) == 0, nil
}

func (access *taskTraceTeamWriteAccess) collectItemRules(manifest *TaskTraceTeamManifest, node, actor string) {
	prefix := node + taskTraceTeamOutstandingPermissionSeparator
	itemOnly := taskTraceTeamCan(manifest, node, "", actor, false) && !taskTraceTeamCan(manifest, node, "", actor, true)
	for key := range manifest.Permissions {
		id, match := strings.CutPrefix(key, prefix)
		if !match || id == "" {
			continue
		}
		if taskTraceTeamCan(manifest, node, id, actor, true) {
			if itemOnly {
				if access.writableItems == nil {
					access.writableItems = make(map[string]bool)
				}
				access.writableItems[id] = true
			}
			continue
		}
		if access.readOnly == nil {
			access.readOnly = make(map[string]bool)
		}
		access.readOnly[id] = true
	}
}

func taskTraceTeamReconcileManifestPermissions(s *xorm.Session, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, snapshot TaskTraceTeamSnapshot, actor string) (bool, error) {
	if manifest.Permissions == nil {
		manifest.Permissions = map[string][]TaskTraceTeamMemberPermission{}
	}
	changed := false
	previousMembers := append([]string{}, manifest.Members...)
	members := append([]string{}, previousMembers...)
	for _, shared := range snapshot.Tasks {
		existing := manifest.Permissions[taskTraceTeamPermissionKey(shared.NodeID, "")]
		mayChangeRoles := len(existing) > 0 && taskTraceTeamCan(manifest, shared.NodeID, "", actor, true)
		if len(existing) == 0 {
			mayChangeRoles = (shared.ParentNode == "" && strings.EqualFold(actor, manifest.Owner)) ||
				(shared.ParentNode != "" && taskTraceTeamCan(manifest, shared.ParentNode, "", actor, true))
		}
		if !mayChangeRoles {
			continue
		}
		members = append(members, shared.Assignees...)
		if shared.Owner != "" {
			members = append(members, shared.Owner)
		}
	}
	normalizedMembers := taskTraceTeamNormalizeMembers(members, manifest.Owner)
	if !reflect.DeepEqual(normalizedMembers, manifest.Members) {
		manifest.Members = normalizedMembers
		changed = true
	}
	binding.Members = normalizedMembers
	// Background reconciliation never changes Windows permissions. Explicit
	// member/permission requests prepare their grants before acquiring the
	// global lock, and the team page reconciles remaining repository access.
	for _, shared := range snapshot.Tasks {
		key := taskTraceTeamPermissionKey(shared.NodeID, "")
		existing, exists := manifest.Permissions[key]
		if !exists && ((shared.ParentNode == "" && !strings.EqualFold(actor, manifest.Owner)) ||
			(shared.ParentNode != "" && !taskTraceTeamCan(manifest, shared.ParentNode, "", actor, true))) {
			continue
		}
		owner := shared.Owner
		assignees := shared.Assignees
		if exists {
			owner = taskTraceTeamPermissionOwner(existing, owner)
			if !taskTraceTeamCan(manifest, shared.NodeID, "", actor, true) {
				assignees = taskTraceTeamPermissionAssignees(existing)
			}
		} else if shared.ParentNode == "" {
			owner = manifest.Owner
		}
		inherited := existing
		if !exists && shared.ParentNode != "" {
			inherited = manifest.Permissions[taskTraceTeamPermissionKey(shared.ParentNode, "")]
		}
		normalized := taskTraceTeamNormalizePermissions(manifest.Members, owner, assignees, inherited)
		if !reflect.DeepEqual(normalized, existing) {
			manifest.Permissions[key] = normalized
			changed = true
		}
		items, _ := taskTraceTeamOutstandingItems(shared.Outstanding)
		for outstandingID := range items {
			outstandingKey := taskTraceTeamPermissionKey(shared.NodeID, outstandingID)
			outstanding, exists := manifest.Permissions[outstandingKey]
			if !exists && !taskTraceTeamCan(manifest, shared.NodeID, "", actor, true) {
				continue
			}
			if !exists {
				outstanding = manifest.Permissions[key]
			}
			normalizedOutstanding := taskTraceTeamNormalizePermissions(manifest.Members, owner, assignees, outstanding)
			if !reflect.DeepEqual(normalizedOutstanding, manifest.Permissions[outstandingKey]) {
				manifest.Permissions[outstandingKey] = normalizedOutstanding
				changed = true
			}
		}
	}
	if changed {
		manifest.Updated = time.Now().UTC()
	}
	return changed, nil
}

func taskTraceTeamFilterSnapshotsPermissions(snapshots []TaskTraceTeamSnapshot, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest) []TaskTraceTeamSnapshot {
	filtered := make([]TaskTraceTeamSnapshot, 0, len(snapshots))
	for _, snapshot := range snapshots {
		// Permission filtering substitutes trusted values, not user edits. Keep
		// each substituted field's base in step or a stale read-only snapshot can
		// look like an intentional deletion during the three-way merge.
		snapshot.Base = taskTraceTeamCopyBase(snapshot.Base)
		tasks := make([]TaskTraceTeamTask, 0, len(snapshot.Tasks))
		for _, task := range snapshot.Tasks {
			readable := taskTraceTeamCan(manifest, task.NodeID, "", snapshot.Actor, false)
			if !readable && binding.NodeTasks[task.NodeID] == 0 {
				continue
			}
			base, hasBase := manifest.Base[task.NodeID]
			if !hasBase {
				base, hasBase = binding.Base[task.NodeID]
			}
			if !readable {
				// A former member can contribute only the exact previously
				// committed events on a known task. Never import their current
				// task fields, hierarchy, removals or unrelated attachments.
				approved := taskTraceAcceptedComments(manifest, snapshot, task)
				if !hasBase || (len(approved) == 0 && len(task.Attachments) == 0) {
					continue
				}
				task = taskTracePublishedCommentProjection(task, base, approved)
				taskTraceFilterPublishedFiles(manifest, &snapshot, &task, nil)
				if len(approved) == 0 && len(task.Attachments) == 0 {
					continue
				}
				snapshot.Base[task.NodeID] = base
				tasks = append(tasks, task)
				continue
			}
			acknowledged, hasAcknowledged := snapshot.Base[task.NodeID]
			if !hasAcknowledged {
				acknowledged = base
				acknowledged.inferred = true
			}
			writable := taskTraceTeamCan(manifest, task.NodeID, "", snapshot.Actor, true)
			if !writable {
				if !hasBase {
					continue
				}
				task.Title = base.Title
				task.Description = base.Description
				task.Done = base.Done
				task.Status = base.Status
				task.PercentDone = nil
				if base.CompletionKnown {
					task.PercentDone = taskTraceCompletionPointer(base.PercentDone)
				}
				accepted := taskTraceAcceptedComments(manifest, snapshot, task)
				task.Comments = taskTraceWritableItemActivities(accepted, task, manifest, snapshot.Actor)
				acknowledged.Title = base.Title
				acknowledged.Description = base.Description
				acknowledged.Done = base.Done
				acknowledged.Status = base.Status
				acknowledged.PercentDone = base.PercentDone
				acknowledged.CompletionKnown = base.CompletionKnown
			}
			items, order := taskTraceTeamOutstandingItems(task.Outstanding)
			baseItems, baseOrder := taskTraceTeamOutstandingItems(base.Outstanding)
			ackItems, ackOrder := taskTraceTeamOutstandingItems(acknowledged.Outstanding)
			ids := map[string]bool{}
			for id := range items {
				ids[id] = true
			}
			for id := range ackItems {
				ids[id] = true
			}
			for _, id := range baseOrder {
				ids[id] = true
			}
			for id := range ids {
				if taskTraceTeamCan(manifest, task.NodeID, id, snapshot.Actor, true) {
					continue
				}
				if value, ok := baseItems[id]; ok {
					items[id] = value
					ackItems[id] = value
				} else {
					delete(items, id)
					delete(ackItems, id)
				}
			}
			order = append(order, baseOrder...)
			ackOrder = append(ackOrder, baseOrder...)
			task.Outstanding = taskTraceTeamOutstandingHTML(items, order)
			if !writable {
				taskTraceFilterPublishedFiles(manifest, &snapshot, &task, items)
			}
			acknowledged.Outstanding = taskTraceTeamOutstandingHTML(ackItems, ackOrder)
			snapshot.Base[task.NodeID] = acknowledged
			tasks = append(tasks, task)
		}
		snapshot.Tasks = tasks
		filtered = append(filtered, snapshot)
	}
	return filtered
}

// An explicit item grant includes the generated activity for that item, even
// if its containing task is read-only. It does not grant ordinary comment access.
func taskTraceWritableItemActivities(previous []TaskTraceTeamComment, task TaskTraceTeamTask, manifest *TaskTraceTeamManifest, actor string) []TaskTraceTeamComment {
	known := make(map[string]bool, len(previous))
	comments := append([]TaskTraceTeamComment(nil), previous...)
	for _, comment := range previous {
		known[comment.ID] = true
	}
	for _, comment := range task.Comments {
		if comment.Deleted || known[comment.ID] || !taskTraceTeamMembersEqual(comment.Author, actor) {
			continue
		}
		id := taskTraceActivityItem(comment.Body)
		if id != "" && taskTraceTeamCan(manifest, task.NodeID, id, actor, true) {
			comments = append(comments, comment)
		}
	}
	return comments
}

func taskTraceTeamProtectSnapshotPermissions(current *TaskTraceTeamSnapshot, previous *TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest, actor string) {
	if current == nil || previous == nil {
		return
	}
	previousTasks := taskTraceTeamTaskMap(*previous)
	filtered := make([]TaskTraceTeamTask, 0, len(current.Tasks))
	for _, task := range current.Tasks {
		if !taskTraceTeamCan(manifest, task.NodeID, "", actor, false) {
			continue
		}
		old, hasOld := previousTasks[task.NodeID]
		if !taskTraceTeamCan(manifest, task.NodeID, "", actor, true) && hasOld {
			currentOutstanding := task.Outstanding
			currentAttachments := task.Attachments
			removals := task.RemovedItems
			comments := taskTraceWritableItemActivities(old.Comments, task, manifest, actor)
			task = old
			task.RemovedItems = removals
			task.Comments = comments
			task.Outstanding = taskTraceTeamProtectOutstandingChanges(currentOutstanding, old.Outstanding, task.NodeID, actor, manifest)
			task.Attachments = taskTraceTeamMergeAttachmentMetadata(old.Attachments, currentAttachments)
		} else if hasOld {
			task.Outstanding = taskTraceTeamProtectOutstandingChanges(task.Outstanding, old.Outstanding, task.NodeID, actor, manifest)
		}
		filtered = append(filtered, task)
	}
	current.Tasks = filtered
}

func taskTraceTeamProtectOutstandingChanges(currentHTML, oldHTML, nodeID, actor string, manifest *TaskTraceTeamManifest) string {
	// Priority is a per-user display preference and is deliberately excluded from
	// collaborative field merging. Preserve the current device's values while the
	// permission filter rebuilds the shared outstanding-item markup.
	localPriorities := taskTraceTeamOutstandingPriorities(currentHTML)
	currentItems, currentOrder := taskTraceTeamOutstandingItems(currentHTML)
	oldItems, oldOrder := taskTraceTeamOutstandingItems(oldHTML)
	result := make(map[string]string, len(oldItems)+len(currentItems))
	for id, value := range oldItems {
		result[id] = value
	}
	order := append([]string{}, oldOrder...)
	seen := map[string]bool{}
	for _, id := range order {
		seen[id] = true
	}
	for _, id := range currentOrder {
		if !taskTraceTeamCan(manifest, nodeID, id, actor, true) {
			continue
		}
		result[id] = currentItems[id]
		if !seen[id] {
			order = append(order, id)
			seen[id] = true
		}
	}
	for id := range oldItems {
		if taskTraceTeamCan(manifest, nodeID, id, actor, true) {
			if _, exists := currentItems[id]; !exists {
				delete(result, id)
			}
		}
	}
	return taskTraceTeamApplyOutstandingPriorities(taskTraceTeamOutstandingHTML(result, order), localPriorities)
}

func taskTraceTeamMergeAttachmentMetadata(groups ...[]TaskTraceTeamAttachment) []TaskTraceTeamAttachment {
	bySource := map[string]TaskTraceTeamAttachment{}
	for _, attachments := range groups {
		for _, attachment := range attachments {
			bySource[taskTraceTeamAttachmentSourceKey(attachment)] = attachment
		}
	}
	result := make([]TaskTraceTeamAttachment, 0, len(bySource))
	for _, attachment := range bySource {
		result = append(result, attachment)
	}
	sort.Slice(result, func(i, j int) bool {
		return taskTraceTeamAttachmentSourceKey(result[i]) < taskTraceTeamAttachmentSourceKey(result[j])
	})
	return result
}

func taskTraceTeamPermissionTargets(s *xorm.Session, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, username string) []TaskTraceTeamPermissionTarget {
	result := []TaskTraceTeamPermissionTarget{}
	nodes := make([]string, 0, len(binding.NodeTasks))
	for node := range binding.NodeTasks {
		nodes = append(nodes, node)
	}
	sort.Strings(nodes)
	for _, node := range nodes {
		taskID := binding.NodeTasks[node]
		if !taskTraceTeamCan(manifest, node, "", username, false) {
			continue
		}
		title := ""
		if task, err := GetTaskByIDSimple(s, taskID); err == nil {
			title = task.Title
		}
		permissions := manifest.Permissions[taskTraceTeamPermissionKey(node, "")]
		permissions = taskTraceTeamNormalizePermissions(manifest.Members, taskTraceTeamPermissionOwner(permissions, manifest.Owner), taskTraceTeamPermissionAssignees(permissions), permissions)
		canManage := strings.EqualFold(manifest.Owner, username) || strings.EqualFold(taskTraceTeamPermissionOwner(permissions, manifest.Owner), username)
		result = append(result, TaskTraceTeamPermissionTarget{NodeID: node, TaskID: taskID, Kind: "task", Title: title, CanManage: canManage, Permissions: permissions})
		base := binding.Base[node]
		items, order := taskTraceTeamOutstandingItems(base.Outstanding)
		for index, outstandingID := range order {
			if !taskTraceTeamCan(manifest, node, outstandingID, username, false) {
				continue
			}
			itemTitle := strings.TrimSpace(taskTraceTeamStripHTML(items[outstandingID]))
			if itemTitle == "" {
				itemTitle = fmt.Sprintf("遗留事项 %d", index+1)
			}
			outstandingPermissions := manifest.Permissions[taskTraceTeamPermissionKey(node, outstandingID)]
			if len(outstandingPermissions) == 0 {
				outstandingPermissions = permissions
			}
			outstandingPermissions = taskTraceTeamNormalizePermissions(manifest.Members, taskTraceTeamPermissionOwner(outstandingPermissions, taskTraceTeamPermissionOwner(permissions, manifest.Owner)), taskTraceTeamPermissionAssignees(outstandingPermissions), outstandingPermissions)
			result = append(result, TaskTraceTeamPermissionTarget{
				NodeID: node, TaskID: taskID, OutstandingID: outstandingID, Kind: "outstanding", Title: itemTitle,
				CanManage: canManage, Permissions: outstandingPermissions,
			})
		}
	}
	return result
}

var taskTraceTeamHTMLTags = regexp.MustCompile(`<[^>]*>`)

func taskTraceTeamStripHTML(value string) string {
	return strings.Join(strings.Fields(taskTraceTeamHTMLTags.ReplaceAllString(value, " ")), " ")
}

func taskTraceTeamApplyPermissionUpdates(existing []TaskTraceTeamMemberPermission, updates map[string]TaskTraceTeamPermissionUpdate) []TaskTraceTeamMemberPermission {
	result := append([]TaskTraceTeamMemberPermission{}, existing...)
	seen := make(map[string]bool, len(result))
	for index := range result {
		key := strings.ToLower(taskTraceTeamMembershipName(result[index].Username))
		seen[key] = true
		if result[index].Owner || result[index].Assignee {
			continue
		}
		if update, ok := updates[key]; ok {
			result[index].Read = update.Read || update.Write
			result[index].Write = update.Write
		}
	}
	for key, update := range updates {
		if seen[key] {
			continue
		}
		username := taskTraceTeamMembershipName(update.Username)
		if username == "" {
			continue
		}
		result = append(result, TaskTraceTeamMemberPermission{
			Username: username,
			Read:     update.Read || update.Write,
			Write:    update.Write,
		})
	}
	return result
}

func taskTraceTeamChangedPermissionMembers(before, after []TaskTraceTeamMemberPermission) map[string]bool {
	previous := taskTraceTeamPermissionMap(before)
	changed := map[string]bool{}
	for key, permission := range taskTraceTeamPermissionMap(after) {
		old, exists := previous[key]
		if !exists || old.Read != permission.Read || old.Write != permission.Write {
			changed[key] = true
		}
	}
	return changed
}

// taskTraceTeamInheritPermissions applies a parent's access floor without
// replacing child-only choices. A permission explicitly changed on the parent
// is copied to matching children; unchanged permissions only raise children
// that would otherwise have less access than their parent.
func taskTraceTeamInheritPermissions(child, parent []TaskTraceTeamMemberPermission, changed map[string]bool) []TaskTraceTeamMemberPermission {
	result := append([]TaskTraceTeamMemberPermission{}, child...)
	indices := make(map[string]int, len(result))
	for index := range result {
		if key := strings.ToLower(taskTraceTeamMembershipName(result[index].Username)); key != "" {
			indices[key] = index
		}
	}
	for _, inherited := range parent {
		key := strings.ToLower(taskTraceTeamMembershipName(inherited.Username))
		if key == "" {
			continue
		}
		index, exists := indices[key]
		if !exists {
			result = append(result, TaskTraceTeamMemberPermission{
				Username: inherited.Username,
				Read:     inherited.Read || inherited.Write,
				Write:    inherited.Write,
			})
			indices[key] = len(result) - 1
			continue
		}
		permission := &result[index]
		if changed[key] && !permission.Owner && !permission.Assignee {
			permission.Read = inherited.Read || inherited.Write
			permission.Write = inherited.Write
			continue
		}
		if inherited.Write {
			permission.Read = true
			permission.Write = true
		} else if inherited.Read {
			permission.Read = true
		}
	}
	return result
}

// Read the same parent links that are published in snapshots. A moved task
// may be in a different local project or underneath an unrelated local task.
// Its saved shared parent (including an explicit zero) remains authoritative.
func taskTraceTeamParentLinks(s *xorm.Session, binding *TaskTraceTeamBinding, includeDeleted bool) (map[string]string, map[string][]string, error) {
	nodes := make(map[int64]string, len(binding.NodeTasks))
	ids := make([]int64, 0, len(binding.NodeTasks))
	for node, id := range binding.NodeTasks {
		if id > 0 && (includeDeleted || !taskTraceTeamTaskDeleted(binding, node)) {
			nodes[id] = node
			ids = append(ids, id)
		}
	}
	parents := map[string]string{}
	children := map[string][]string{}
	if len(ids) == 0 {
		return parents, children, nil
	}
	var rows []taskTraceTeamPermissionParentRow
	query := taskTraceTeamPermissionParents(s).In("t.id", ids)
	if !includeDeleted {
		query = query.Where("t.deleted_at IS NULL")
	}
	if err := query.Asc("t.id", "r.other_task_id").Find(&rows); err != nil {
		return nil, nil, err
	}
	for _, row := range rows {
		if row.TaskID == binding.RootTaskID {
			continue
		}
		parentID := row.LocalParentID
		if row.SharedParentID != nil {
			parentID = *row.SharedParentID
		}
		node, parent := nodes[row.TaskID], nodes[parentID]
		// As in the shared snapshot, a legacy task with several mapped
		// local parents uses the first one ordered by task ID.
		if node == "" || parent == "" || parents[node] != "" {
			continue
		}
		parents[node] = parent
		children[parent] = append(children[parent], node)
	}
	return parents, children, nil
}

func taskTraceTeamPermissionHierarchy(s *xorm.Session, binding *TaskTraceTeamBinding, rootNode string) ([]string, map[string]string, error) {
	parents, children, err := taskTraceTeamParentLinks(s, binding, false)
	if err != nil {
		return nil, nil, err
	}
	// Apply each parent's actual changes before visiting its descendants.
	ordered := []string{rootNode}
	seen := map[string]bool{rootNode: true}
	for i := 0; i < len(ordered); i++ {
		for _, child := range children[ordered[i]] {
			if seen[child] {
				return nil, nil, errors.New("shared task permission hierarchy contains a cycle")
			}
			seen[child] = true
			ordered = append(ordered, child)
		}
	}
	return ordered, parents, nil
}

// Check the current repository identity both before preparing folder access
// and under the share lock. A saved local owner or an old per-node owner
// entry alone is not authority to change collaboration permissions.
func taskTraceTeamReadManagementManifest(binding *TaskTraceTeamBinding, actor string, manifest *TaskTraceTeamManifest) error {
	if binding.Secret == "" || binding.RootTaskID <= 0 {
		return ErrGenericForbidden{}
	}
	if err := taskTraceTeamReadBindingManifest(binding, actor, manifest); err != nil {
		if errors.Is(err, errTaskTraceMembershipRemoved) || (manifest.ShareID != "" &&
			(manifest.ShareID != binding.ShareID || manifest.TokenHash != taskTraceTeamTokenHash(binding.Secret))) {
			return ErrGenericForbidden{}
		}
		return err
	}
	if !taskTraceTeamMembersEqual(manifest.Owner, binding.Owner) || manifest.RootNode == "" || binding.NodeTasks[manifest.RootNode] != binding.RootTaskID {
		return ErrGenericForbidden{}
	}
	return nil
}

func taskTraceTeamReadPermissionTarget(binding *TaskTraceTeamBinding, actor, node string, request TaskTraceTeamPermissionsRequest, manifest *TaskTraceTeamManifest) ([]TaskTraceTeamMemberPermission, error) {
	if err := taskTraceTeamReadManagementManifest(binding, actor, manifest); err != nil {
		return nil, err
	}
	existing := manifest.Permissions[taskTraceTeamPermissionKey(node, request.OutstandingID)]
	if request.OutstandingID != "" && len(existing) == 0 {
		existing = manifest.Permissions[node]
	}
	if !taskTraceTeamMembersEqual(manifest.Owner, actor) && !taskTraceTeamMembersEqual(taskTraceTeamPermissionOwner(existing, manifest.Owner), actor) {
		return nil, ErrGenericForbidden{}
	}
	if request.OutstandingID != "" {
		items, _ := taskTraceTeamOutstandingItems(binding.Base[node].Outstanding)
		if _, exists := items[request.OutstandingID]; !exists {
			return nil, errors.New("outstanding item does not exist")
		}
	}
	if len(request.Permissions) == 0 && request.Assignees == nil {
		return nil, errors.New("permissions or assignees are required")
	}
	for _, permission := range request.Permissions {
		if !taskTraceTeamContainsMember(manifest.Members, permission.Username) {
			return nil, errors.New("permission member does not belong to this collaboration")
		}
	}
	return existing, nil
}

func TaskTraceTeamConfigurePermissions(s *xorm.Session, a web.Auth, request TaskTraceTeamPermissionsRequest) (*TaskTraceTeamStatus, error) {
	if err := taskTraceTeamPreparePermissionAccess(a, request); err != nil {
		return nil, err
	}
	taskTraceTeamMu.Lock()
	defer taskTraceTeamMu.Unlock()
	u, err := user.GetFromAuth(a)
	if err != nil {
		return nil, err
	}
	state, err := taskTraceTeamLoadState()
	if err != nil {
		return nil, err
	}
	binding := taskTraceTeamFindBinding(&state, request.ShareID)
	if binding == nil {
		return nil, errors.New("team task does not exist")
	}
	nodeID := taskTraceTeamNodeForTask(binding, request.TaskID)
	if nodeID == "" {
		return nil, errors.New("task does not belong to this collaboration")
	}
	release, err := taskTraceTeamAcquireShareLock(binding)
	if err != nil {
		return nil, err
	}
	defer release()
	var manifest TaskTraceTeamManifest
	manifestPath := filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "manifest.json")
	existing, err := taskTraceTeamReadPermissionTarget(binding, u.Username, nodeID, request, &manifest)
	if err != nil {
		return nil, err
	}
	if manifest.Permissions == nil {
		manifest.Permissions = make(map[string][]TaskTraceTeamMemberPermission)
	}
	key := taskTraceTeamPermissionKey(nodeID, request.OutstandingID)
	if len(existing) == 0 {
		existing = taskTraceTeamNormalizePermissions(manifest.Members, manifest.Owner, nil, nil)
	}
	updates := map[string]TaskTraceTeamPermissionUpdate{}
	for _, permission := range request.Permissions {
		username := taskTraceTeamMembershipName(permission.Username)
		if username != "" {
			updates[strings.ToLower(username)] = permission
		}
	}
	if request.Assignees != nil {
		if request.OutstandingID != "" {
			return nil, errors.New("outstanding items cannot have separate assignees")
		}
		assignees := []string{}
		for _, candidate := range *request.Assignees {
			username := taskTraceTeamMembershipName(candidate)
			if username == "" || !taskTraceTeamContainsMember(manifest.Members, username) {
				return nil, fmt.Errorf("协作成员 %q 不在共享人员名单中", candidate)
			}
			if !taskTraceTeamContainsMember(assignees, username) {
				assignees = append(assignees, username)
			}
		}
		owner := taskTraceTeamPermissionOwner(existing, manifest.Owner)
		manifest.Permissions[key] = taskTraceTeamNormalizePermissions(manifest.Members, owner, assignees, existing)
	} else {
		if request.OutstandingID != "" {
			owner := taskTraceTeamPermissionOwner(existing, manifest.Owner)
			assignees := taskTraceTeamPermissionAssignees(existing)
			updated := taskTraceTeamNormalizePermissions(manifest.Members, owner, assignees, taskTraceTeamApplyPermissionUpdates(existing, updates))
			if taskPermissions := manifest.Permissions[taskTraceTeamPermissionKey(nodeID, "")]; len(taskPermissions) > 0 {
				updated = taskTraceTeamNormalizePermissions(manifest.Members, owner, assignees, taskTraceTeamInheritPermissions(updated, taskPermissions, nil))
			}
			manifest.Permissions[key] = updated
		} else {
			owner := taskTraceTeamPermissionOwner(existing, manifest.Owner)
			assignees := taskTraceTeamPermissionAssignees(existing)
			updatedParent := taskTraceTeamNormalizePermissions(manifest.Members, owner, assignees, taskTraceTeamApplyPermissionUpdates(existing, updates))
			targetNodes, parentNodes, err := taskTraceTeamPermissionHierarchy(s, binding, nodeID)
			if err != nil {
				return nil, err
			}
			if parentNode := parentNodes[nodeID]; parentNode != "" {
				if parentPermissions := manifest.Permissions[taskTraceTeamPermissionKey(parentNode, "")]; len(parentPermissions) > 0 {
					updatedParent = taskTraceTeamNormalizePermissions(manifest.Members, owner, assignees, taskTraceTeamInheritPermissions(updatedParent, parentPermissions, nil))
				}
			}
			changedMembers := taskTraceTeamChangedPermissionMembers(existing, updatedParent)
			manifest.Permissions[key] = updatedParent

			// Propagate only the parent's actual changes. Existing child-only members
			// and stronger unchanged permissions remain intact, while every child is
			// still guaranteed at least the access currently granted by its parent.
			for _, targetNode := range targetNodes {
				targetKey := taskTraceTeamPermissionKey(targetNode, "")
				if targetNode != nodeID {
					target := manifest.Permissions[targetKey]
					inherited := manifest.Permissions[taskTraceTeamPermissionKey(parentNodes[targetNode], "")]
					if len(target) == 0 {
						target = inherited
					}
					targetOwner := taskTraceTeamPermissionOwner(target, manifest.Owner)
					targetAssignees := taskTraceTeamPermissionAssignees(target)
					manifest.Permissions[targetKey] = taskTraceTeamNormalizePermissions(manifest.Members, targetOwner, targetAssignees, taskTraceTeamInheritPermissions(target, inherited, changedMembers))
				}
				targetPermissions := manifest.Permissions[targetKey]
				targetOwner := taskTraceTeamPermissionOwner(targetPermissions, manifest.Owner)
				items, _ := taskTraceTeamOutstandingItems(binding.Base[targetNode].Outstanding)
				for outstandingID := range items {
					outstandingKey := taskTraceTeamPermissionKey(targetNode, outstandingID)
					outstanding := manifest.Permissions[outstandingKey]
					if len(outstanding) == 0 {
						outstanding = manifest.Permissions[targetKey]
					}
					outstandingOwner := taskTraceTeamPermissionOwner(outstanding, targetOwner)
					outstandingAssignees := taskTraceTeamPermissionAssignees(outstanding)
					manifest.Permissions[outstandingKey] = taskTraceTeamNormalizePermissions(manifest.Members, outstandingOwner, outstandingAssignees, taskTraceTeamInheritPermissions(outstanding, targetPermissions, changedMembers))
				}
			}
		}
	}
	manifest.Updated = time.Now().UTC()
	if err := taskTraceTeamWriteManifest(manifestPath, &manifest); err != nil {
		return nil, err
	}
	binding.Members = manifest.Members
	if err := taskTraceTeamSaveState(state); err != nil {
		return nil, err
	}
	status, err := taskTraceTeamStatusLockedFast(s, a, state)
	return &status, err
}

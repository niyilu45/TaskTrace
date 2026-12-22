// Vikunja is a to-do list application to facilitate your life.
// Copyright 2018-present Vikunja and contributors. All rights reserved.
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package models

import (
	"slices"
	"strings"
	"time"

	"code.vikunja.io/api/pkg/web"
	"xorm.io/xorm"
)

// Positive IDs are explicitly removed local views. Permission loss is temporary:
// it must neither trigger compaction nor be undone by restoring a removed view.
const taskTraceAccessHidden int64 = -1

func taskTraceTeamUnreadable(manifest *TaskTraceTeamManifest, actor string, snapshots []TaskTraceTeamSnapshot) map[string]bool {
	hidden := map[string]bool{}
	for _, snapshot := range snapshots {
		for _, task := range snapshot.Tasks {
			if !taskTraceTeamCan(manifest, task.NodeID, "", actor, false) {
				hidden[task.NodeID] = true
			}
		}
	}
	return hidden
}

func taskTraceTeamApplyVisibility(s *xorm.Session, a web.Auth, state *taskTraceTeamState, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, actor string, hidden map[string]bool) error {
	for node := range binding.HiddenClean {
		if binding.NodeTasks[node] == 0 || taskTraceTeamCan(manifest, node, "", actor, false) {
			delete(binding.HiddenClean, node)
		}
	}
	binding.DeniedRead = map[string]bool{}
	for key := range manifest.Permissions {
		node, item, found := strings.Cut(key, taskTraceTeamOutstandingPermissionSeparator)
		if found && !taskTraceTeamCan(manifest, node, item, actor, false) {
			binding.DeniedRead[key] = true
		}
	}
	var hide, restore []int64
	for node, id := range binding.NodeTasks {
		if !taskTraceTeamCan(manifest, node, "", actor, false) {
			hidden[node] = true
		}
		if hidden[node] {
			binding.DeniedRead[node] = true
		}
		if hidden[node] && !taskTraceOtherReadableBinding(state, binding, id, actor) {
			hide = append(hide, id)
		} else {
			restore = append(restore, id)
		}
	}
	changed := false
	set := func(ids []int64, from, to int64) error {
		if len(ids) == 0 {
			return nil
		}
		count, err := s.In("id", ids).Where("task_trace_hidden_by = ?", from).NoAutoTime().
			Cols("task_trace_hidden_by").Update(&Task{TaskTraceHiddenBy: to})
		changed = changed || count != 0
		return err
	}
	if err := set(hide, 0, taskTraceAccessHidden); err != nil {
		return err
	}
	if err := set(restore, taskTraceAccessHidden, 0); err != nil || !changed {
		return err
	}
	return taskTraceLocalViewChanged(s, a, binding.RootTaskID)
}

// An independently shared child can also belong to a shared parent. Neither
// the order in team-sync.json nor a temporarily offline link decides access.
func taskTraceOtherReadableBinding(state *taskTraceTeamState, binding *TaskTraceTeamBinding, id int64, actor string) bool {
	for i := range state.Bindings {
		other := &state.Bindings[i]
		if binding.ShareID == other.ShareID {
			continue
		}
		node := taskTraceTeamNodeForTask(other, id)
		if node != "" && (taskTraceTeamMembersEqual(other.Owner, actor) || (!other.LastSync.IsZero() && !other.DeniedRead[node])) {
			return true
		}
	}
	return false
}

// A deleted ancestor can temporarily remove a hidden task from our published
// snapshot. Remember a local digest only after comparing with a known copy.
// The digest controls only the warning, never visibility or publication.
func taskTraceHiddenContentDigest(task TaskTraceTeamTask) string {
	task.ParentNode = ""
	task.Updated = time.Time{}
	return taskTraceTeamSnapshotHash(TaskTraceTeamSnapshot{Tasks: []TaskTraceTeamTask{task}})
}

// Do not apply a filtered snapshot over a local save that was allowed when
// written. Keep the last published row and its original three-way merge base
// until access returns. Other tasks in the same share can still synchronize.
func taskTraceProtectPendingEdits(raw, filtered TaskTraceTeamSnapshot, previous *TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest, binding *TaskTraceTeamBinding, pending map[string]bool) bool {
	if taskTraceTeamMembersEqual(manifest.Owner, raw.Actor) || (previous == nil && binding.LastSync.IsZero() && binding.LastSnapshotHash == "") {
		return false
	}
	restrictedItems := map[string]bool{}
	for key := range manifest.Permissions {
		if node, id, ok := strings.Cut(key, taskTraceTeamOutstandingPermissionSeparator); ok && !taskTraceTeamCan(manifest, node, id, raw.Actor, true) {
			restrictedItems[node] = true
		}
	}
	old := map[string]TaskTraceTeamTask{}
	if previous != nil {
		old = taskTraceTeamTaskMap(*previous)
	}
	next := taskTraceTeamTaskMap(filtered)
	blocked := false
	for _, task := range raw.Tasks {
		node := task.NodeID
		if pending[node] || (!restrictedItems[node] && taskTraceTeamCan(manifest, node, "", raw.Actor, true)) {
			continue
		}
		was, known := old[node]
		allowed, visible := next[node]
		if !visible {
			allowed = was
		}
		if !known {
			// A newly added child can lose its inherited write grant before
			// it ever receives a permission entry in the manifest.
			_, previouslyBound := binding.Base[node]
			if !previouslyBound && (task.ParentNode == "" || len(manifest.Permissions[node]) > 0 || taskTraceTeamCan(manifest, task.ParentNode, "", raw.Actor, true)) {
				continue
			}
		} else if taskTraceSamePublishedTask(task, allowed) {
			if !visible && !taskTraceTeamCan(manifest, node, "", raw.Actor, false) {
				if binding.HiddenClean == nil {
					binding.HiddenClean = map[string]string{}
				}
				binding.HiddenClean[node] = taskTraceHiddenContentDigest(task)
			}
			continue
		}
		pending[node] = true
		if !known && !visible && binding.DeniedRead[node] && !taskTraceTeamCan(manifest, node, "", raw.Actor, false) {
			if digest := binding.HiddenClean[node]; digest != "" && digest == taskTraceHiddenContentDigest(task) {
				continue
			}
		}
		blocked = true
	}
	return blocked
}

func taskTraceActivityItem(body string) string {
	if !strings.Contains(body, taskTraceOutstandingActivityType) {
		return ""
	}
	_, _, id := taskTraceReviewActivity(body)
	return id
}

func taskTraceRestrictedActivity(body, node, actor string, manifest *TaskTraceTeamManifest) bool {
	id := taskTraceActivityItem(body)
	return id != "" && !taskTraceTeamCan(manifest, node, id, actor, false)
}

// Apply the recipient's visibility only to their local view. Filtering the
// shared baseline would let a restricted reader delete other people's items.
type taskTraceRestrictedFiles map[string]map[string]bool

func taskTraceTeamFilterPrivateItems(snapshots []TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest, actor string) taskTraceRestrictedFiles {
	hidden, visible := taskTraceRestrictedFiles{}, taskTraceRestrictedFiles{}
	if taskTraceTeamMembersEqual(manifest.Owner, actor) {
		return hidden
	}
	restricted := map[string]bool{}
	for key := range manifest.Permissions {
		node, id, found := strings.Cut(key, taskTraceTeamOutstandingPermissionSeparator)
		if found && !taskTraceTeamCan(manifest, node, id, actor, false) {
			restricted[node] = true
		}
	}
	// An old attachment row follows the moved item's current visibility.
	// Regranting just its previous location must not make the original file
	// public, or trigger recovery of a missing file the user still cannot see.
	moved := map[string]bool{}
	for _, route := range manifest.ItemRoutes {
		if route.From == route.To || route.Item == "" ||
			(taskTraceTeamCan(manifest, route.To, "", actor, false) && taskTraceTeamCan(manifest, route.To, route.Item, actor, false)) {
			continue
		}
		// Deleting the moved item does not make its historical activity
		// or original photo public. A new item at the source is separate.
		if taskTraceTeamBaseValue(manifest.Base[route.From], route.field()) != "" {
			continue
		}
		moved[taskTraceTeamPermissionKey(route.From, route.Item)] = true
		restricted[route.From] = true
	}
	if len(restricted) == 0 {
		return hidden
	}
	reused, independent := taskTraceReusedMoveFiles(snapshots, manifest, actor, moved)
	for _, route := range manifest.ItemRoutes {
		scope := taskTraceTeamPermissionKey(route.From, route.Item)
		if moved[scope] {
			body := taskTraceTeamBaseValue(manifest.Base[route.To], route.field())
			hidden.recordExcept(route.From, body, reused[scope])
		}
	}
	for index := range snapshots {
		snapshot := &snapshots[index]
		snapshot.Tasks = slices.Clone(snapshot.Tasks)
		for i := range snapshot.Tasks {
			task := &snapshot.Tasks[i]
			node := task.NodeID
			if !restricted[node] {
				continue
			}
			record := func(body, id string) bool {
				body = taskTraceTeamCanonicalAttachmentPaths(body, task.Attachments)
				if id != "" && (moved[taskTraceTeamPermissionKey(node, id)] || !taskTraceTeamCan(manifest, node, id, actor, false)) {
					hidden.recordExcept(node, body, reused[taskTraceTeamPermissionKey(node, id)])
					return true
				}
				visible.record(node, body)
				return false
			}
			record(task.Description, "")
			items, _ := taskTraceTeamOutstandingItems(task.Outstanding)
			for id, body := range items {
				record(body, id)
			}
			task.Comments = slices.DeleteFunc(slices.Clone(task.Comments), func(comment TaskTraceTeamComment) bool {
				return record(comment.Body, taskTraceActivityItem(comment.Body))
			})
		}
	}
	taskTraceHideMovedCopies(manifest, actor, hidden)
	for node := range restricted {
		items, _ := taskTraceTeamOutstandingItems(manifest.Base[node].Outstanding)
		for id, body := range items {
			if !taskTraceTeamCan(manifest, node, id, actor, false) {
				hidden.recordExcept(node, body, reused[taskTraceTeamPermissionKey(node, id)])
			}
		}
		for id := range visible[node] {
			delete(hidden[node], id)
		}
	}
	for _, snapshot := range snapshots {
		for i := range snapshot.Tasks {
			task := &snapshot.Tasks[i]
			if len(hidden[task.NodeID]) > 0 || len(independent[task.NodeID]) > 0 {
				task.Attachments = slices.DeleteFunc(slices.Clone(task.Attachments), func(file TaskTraceTeamAttachment) bool {
					original, ok := independent[task.NodeID][file.ID]
					return hidden[task.NodeID][file.ID] || (ok && !visible[task.NodeID][file.ID] &&
						(original.Name != file.Name || original.Size != file.Size || original.Mime != file.Mime))
				})
			}
		}
	}
	return hidden
}

func (files taskTraceRestrictedFiles) record(node, body string) {
	files.recordExcept(node, body, nil)
}

func (files taskTraceRestrictedFiles) recordExcept(node, body string, omit map[string]bool) {
	for _, match := range taskTraceTeamAttachmentReference.FindAllString(body, -1) {
		if id, ok := strings.CutPrefix(match, "tasktrace-team-attachment:"); ok && !omit[id] {
			if files[node] == nil {
				files[node] = map[string]bool{}
			}
			files[node][id] = true
		}
	}
}

// Keep an existing local attachment and its ID intact across revocations.
// This also covers duplicate uploads of the same image under different IDs.
func (files taskTraceRestrictedFiles) apply(s *xorm.Session, binding *TaskTraceTeamBinding, local TaskTraceTeamSnapshot, excluded map[string]bool) error {
	var hide []int64
	for _, task := range local.Tasks {
		node := task.NodeID
		if excluded[node] {
			continue
		}
		for _, file := range task.Attachments {
			if file.SourceTaskID == binding.NodeTasks[node] && files[node][file.ID] {
				hide = append(hide, file.SourceAttachmentID)
			}
		}
	}
	for key, id := range binding.LocalAttachments {
		node, hash, ok := strings.Cut(key, ":")
		if !ok || excluded[node] {
			continue
		}
		if files[node][hash] {
			hide = append(hide, id)
		}
	}
	return taskTraceSetRestrictedFiles(s, hide, true)
}

func taskTraceSetRestrictedFiles(s *xorm.Session, ids []int64, restricted bool) error {
	for batch := range slices.Chunk(ids, 500) {
		if _, err := s.In("id", batch).Where("task_trace_restricted = ?", !restricted).
			Cols("task_trace_restricted").Update(&TaskAttachment{TaskTraceRestricted: restricted}); err != nil {
			return err
		}
	}
	return nil
}

// A missing denial is not evidence that the user should see a previously
// hidden image. A move or deletion can remove the last original URL from
// every snapshot. Wait for the merged, readable content to reference it.
func (files taskTraceRestrictedFiles) restoreVisible(s *xorm.Session, binding *TaskTraceTeamBinding, task TaskTraceTeamTask, hidden taskTraceRestrictedFiles) error {
	node := task.NodeID
	if len(files[node]) == 0 {
		return nil
	}
	refs := taskTraceTeamLiveAttachmentRefs(task)
	var restore []int64
	for digest := range files[node] {
		id := binding.LocalAttachments[taskTraceTeamLocalAttachmentKey(node, digest)]
		if id > 0 && !hidden[node][digest] && taskTraceTeamAttachmentReferenced(refs, digest, binding.NodeTasks[node], id) {
			restore = append(restore, id)
		}
	}
	return taskTraceSetRestrictedFiles(s, restore, false)
}

// Check archived notices against the last applied permissions even offline.
// Older notices have no item ID. Hide unresolved links on restricted lists
// until a later sync can associate the comment with a readable item.
func taskTraceTeamNoticeVisible(binding *TaskTraceTeamBinding, notice *TaskTraceTeamNotification) bool {
	if notice.NodeID != "" && (notice.TaskID == 0 || taskTraceTeamTaskDeleted(binding, notice.NodeID)) {
		return false
	}
	if binding.DeniedRead[notice.NodeID] || binding.DeniedRead[taskTraceTeamPermissionKey(notice.NodeID, notice.OutstandingID)] {
		return false
	}
	if notice.OutstandingID == "" && notice.SharedCommentID != "" && notice.CommentID == 0 {
		for key := range binding.DeniedRead {
			if strings.HasPrefix(key, notice.NodeID+taskTraceTeamOutstandingPermissionSeparator) {
				return false
			}
		}
	}
	return true
}

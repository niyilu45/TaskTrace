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

	"xorm.io/xorm"
)

// The same item can be edited on a replica still looking at its old task.
// Forward only edits whose baseline contains the original ID: old lists may
// reuse a short ID on unrelated tasks. Routes contain no text or file data.
type taskTraceItemRoute struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Item     string `json:"item"`
	Original string `json:"original,omitempty"`
}

func (r taskTraceItemRoute) field() string { return "outstanding:" + r.Item }

func (r taskTraceItemRoute) shiftBase(bases map[string]TaskTraceTeamBase) {
	old := bases[r.From]
	next := bases[r.To]
	value := taskTraceTeamBaseValue(old, r.field())
	if value == "" {
		return
	}
	taskTraceTeamSetBaseValue(&old, r.field(), "")
	if taskTraceTeamBaseValue(next, r.field()) == "" {
		taskTraceTeamSetBaseValue(&next, r.field(), value)
	}
	bases[r.From], bases[r.To] = old, next
}

func (r *taskTraceItemRoute) prepareSource(manifest *TaskTraceTeamManifest, local *TaskTraceTeamSnapshot, origin string) bool {
	source := manifest.Base[r.From]
	original := taskTraceTeamBaseValue(source, r.field())
	if original == "" {
		if manifest.AcceptedFields[taskTraceRemovalCheckpoint(manifest.ShareID, r.From, r.Item)] != "removed" {
			return false
		}
		original = taskTraceTeamBaseValue(local.Base[origin], r.field())
		if original == "" {
			return false
		}
		for _, prior := range manifest.ItemRoutes {
			if prior.To != r.From || prior.Item != r.Item {
				continue
			}
			// Deletion at a prior destination competes with edits from all
			// earlier locations. Keep that choice at the latest task even
			// when another drag arrives before the review is resolved.
			if taskTraceTeamBaseValue(manifest.Base[r.To], r.field()) != "" {
				return false
			}
			manifest.AcceptedFields[taskTraceRemovalCheckpoint(manifest.ShareID, r.To, r.Item)] = "removed"
			return true
		}
		// A delete at the original location can arrive before the move.
		// The mover still has the exact source baseline.
		old := taskTraceTeamTaskMap(*local)[r.From]
		original = taskTraceTeamCanonicalAttachmentPaths(original, old.Attachments)
		taskTraceTeamSetBaseValue(&source, r.field(), original)
		manifest.Base[r.From] = source
	}
	r.Original = taskTraceTeamVersion(taskTraceTeamCanonicalFieldValue(TaskTraceTeamTask{}, r.field(), original))
	return true
}

// Serialize location changes under the share lock. Moving from a stale
// source redirects earlier writers too, without forking their content.
// Flatten chains so moving back never builds a cycle.
func taskTraceCommitLocations(manifest *TaskTraceTeamManifest, local *TaskTraceTeamSnapshot, moves []taskTraceItemTransfer, pending map[string]bool, decisions map[string]taskTraceTeamResolutionRecord, observed []TaskTraceTeamSnapshot) bool {
	changed := false
	for _, m := range moves {
		if pending[m.from] || pending[m.to] || m.from == m.to || m.deleted {
			continue
		}
		origin := m.from
		key := taskTraceTeamPermissionKey(origin, m.id)
		if prior, ok := manifest.ItemRoutes[key]; ok {
			if prior.To == m.to {
				continue
			}
			// Independent drags from one old position are serialized under
			// the share lock. Move the latest shared item, not a second copy.
			m.from = prior.To
			key = taskTraceTeamPermissionKey(m.from, m.id)
		}
		r := taskTraceItemRoute{From: m.from, To: m.to, Item: m.id}
		if r.acceptDecision(manifest, local, decisions, observed) {
			changed = true
		}
		if !r.prepareSource(manifest, local, origin) {
			continue
		}
		if manifest.ItemRoutes == nil {
			manifest.ItemRoutes = map[string]taskTraceItemRoute{}
		}
		delete(manifest.ItemRoutes, taskTraceTeamPermissionKey(m.to, m.id))
		for k, old := range manifest.ItemRoutes {
			if old.Item == m.id && old.To == m.from {
				old.To = m.to
				manifest.ItemRoutes[k] = old
			}
		}
		manifest.ItemRoutes[key] = r
		old, next := manifest.Base[r.From], manifest.Base[r.To]
		r.shiftBase(manifest.Base)
		taskTraceRememberItemChanges(manifest, r.From, old.Outstanding, manifest.Base[r.From].Outstanding)
		taskTraceRememberItemChanges(manifest, r.To, next.Outstanding, manifest.Base[r.To].Outstanding)
		changed = true
	}
	return changed
}

// Some legacy clients keep an edited source and import an unchanged copy at
// the destination. Compare both against that device's baselines. Never replace
// a second independent edit or treat the imported copy as an edit by its user.
func (r taskTraceItemRoute) reconcileCopies(snapshot *TaskTraceTeamSnapshot, source, target *TaskTraceTeamTask, value, copyValue string) (useSource, removeSource bool) {
	field := r.field()
	current := taskTraceTeamCanonicalFieldValue(*source, field, value)
	old := taskTraceTeamCanonicalFieldValue(*source, field, taskTraceTeamBaseValue(snapshot.Base[r.From], field))
	other := taskTraceTeamCanonicalFieldValue(*target, field, copyValue)
	if current == old || current == other {
		return false, true
	}
	base := snapshot.Base[r.To]
	if other != taskTraceTeamCanonicalFieldValue(*target, field, taskTraceTeamBaseValue(base, field)) {
		return false, false
	}
	// The source edit was made against its original baseline. Keep it for
	// three-way merge even when a newer destination was already downloaded.
	taskTraceTeamSetBaseValue(&base, field, "")
	snapshot.Base[r.To] = base
	return true, true
}

// Only the destination receives attachments referenced by the moved item.
// Canonicalize each local URL against its original task before combining
// metadata. Numeric attachment IDs are not portable between replicas.
func (r taskTraceItemRoute) project(snapshot *TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest, tasks map[string]*TaskTraceTeamTask) (retiredCopy bool) {
	source, target := tasks[r.From], tasks[r.To]
	if source == nil || r.From == r.To || r.Item == "" {
		return
	}
	items, order := taskTraceTeamOutstandingItems(source.Outstanding)
	value, exists := items[r.Item]
	if taskTraceTeamBaseValue(snapshot.Base[r.From], r.field()) == "" {
		// A delete was undone offline after it had been acknowledged. Only
		// discard an exact replay at the retired source while the item still
		// exists at the destination. A reused ID alone is not evidence.
		if exists && r.Original != "" &&
			manifest.AcceptedFields[taskTraceRemovalCheckpoint(manifest.ShareID, r.From, r.Item)] == "removed" &&
			taskTraceTeamBaseValue(manifest.Base[r.To], r.field()) != "" &&
			r.Original == taskTraceTeamVersion(taskTraceTeamCanonicalFieldValue(*source, r.field(), value)) {
			delete(items, r.Item)
			source.Outstanding = taskTraceTeamOutstandingHTML(items, order)
		}
		return
	}
	if exists {
		if !taskTraceTeamCan(manifest, r.To, "", snapshot.Actor, false) || !taskTraceTeamCan(manifest, r.To, r.Item, snapshot.Actor, true) {
			// This stale snapshot cannot contribute to the new location.
			delete(items, r.Item)
			source.Outstanding = taskTraceTeamOutstandingHTML(items, order)
			return
		}
		if target == nil {
			// A newly-created destination can be absent on the stale
			// editor. Project only after hierarchy import, so the synthetic
			// row cannot create a task or change its actual parent.
			base, known := manifest.Base[r.To]
			if !known {
				return
			}
			base.Outstanding = ""
			snapshot.Base[r.To] = base
			next := taskTracePublishedCommentProjection(TaskTraceTeamTask{NodeID: r.To}, base, nil)
			target = &next
			tasks[r.To] = target
		}
		other, nextOrder := taskTraceTeamOutstandingItems(target.Outstanding)
		if duplicate, found := other[r.Item]; found {
			useSource, remove := r.reconcileCopies(snapshot, source, target, value, duplicate)
			if !useSource {
				if remove {
					delete(items, r.Item)
					source.Outstanding = taskTraceTeamOutstandingHTML(items, order)
					return true
				}
				return
			}
		}
		delete(items, r.Item)
		source.Outstanding = taskTraceTeamOutstandingHTML(items, order)
		value = taskTraceTeamCanonicalAttachmentPaths(value, source.Attachments)
		other[r.Item] = value
		target.Outstanding = taskTraceTeamOutstandingHTML(other, nextOrder)
		for _, file := range source.Attachments {
			if strings.Contains(value, "tasktrace-team-attachment:"+file.ID) {
				target.Attachments = taskTraceTeamMergeAttachmentMetadata(target.Attachments, []TaskTraceTeamAttachment{file})
			}
		}
	} else if target == nil || taskTraceTeamFieldValue(*target, r.field()) == "" {
		// A missing row on an old client is not a request to delete the
		// destination. Only a move or a real content edit travels.
		return
	}
	r.shiftBase(snapshot.Base)
	return false
}

func taskTraceProjectItemRoutes(snapshot *TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest) {
	if len(manifest.ItemRoutes) == 0 {
		return
	}
	snapshot.Tasks = slices.Clone(snapshot.Tasks)
	snapshot.Base = taskTraceTeamCopyBase(snapshot.Base)
	tasks := make(map[string]*TaskTraceTeamTask, len(snapshot.Tasks))
	for i := range snapshot.Tasks {
		tasks[snapshot.Tasks[i].NodeID] = &snapshot.Tasks[i]
	}
	var copies []taskTraceItemRoute
	for _, r := range manifest.ItemRoutes {
		if r.project(snapshot, manifest, tasks) {
			copies = append(copies, r)
		}
	}
	// A replayed decision can recreate an unchanged copy on an intermediate
	// task. Its baseline is only a fallback after all actual moves have brought
	// their own editing baselines, regardless of route iteration order.
	for _, r := range copies {
		r.shiftBase(snapshot.Base)
	}
	if len(tasks) > len(snapshot.Tasks) {
		for _, task := range snapshot.Tasks {
			delete(tasks, task.NodeID)
		}
		for _, task := range tasks {
			snapshot.Tasks = append(snapshot.Tasks, *task)
		}
	}
}

// A writer may still be editing the old list when someone else moves the
// item into a task they cannot update. Do not publish their edit as a new
// item in the source. Preserve the local before/after pair until reauthorized.
func taskTraceHoldMovedEdits(local TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest, pending map[string]bool) bool {
	if len(manifest.ItemRoutes) == 0 {
		return false
	}
	tasks := taskTraceTeamTaskMap(local)
	held := false
	for _, r := range manifest.ItemRoutes {
		if r.withheld(local, manifest, tasks[r.From]) {
			pending[r.From], pending[r.To] = true, true
			held = true
		}
	}
	return held
}

func (r taskTraceItemRoute) withheld(local TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest, task TaskTraceTeamTask) bool {
	if taskTraceTeamCan(manifest, r.To, "", local.Actor, false) && taskTraceTeamCan(manifest, r.To, r.Item, local.Actor, true) {
		return false
	}
	prior := taskTraceTeamBaseValue(local.Base[r.From], r.field())
	if prior == "" {
		return false
	}
	value := taskTraceTeamFieldValue(task, r.field())
	return value != "" && taskTraceTeamCanonicalFieldValue(task, r.field(), value) != taskTraceTeamCanonicalFieldValue(task, r.field(), prior)
}

// Older senders cannot follow a route. Once a source edit is present at its
// destination, acknowledge that exact original transition too. On the next
// pull the sender can retire its stale row without an edit-vs-empty prompt.
// Never acknowledge an unresolved option or an edit that was only observed.
func taskTraceAcknowledgeRoutedEdits(manifest *TaskTraceTeamManifest, observed []TaskTraceTeamSnapshot, merged map[string]TaskTraceTeamBase, unresolved map[string]map[string]string, excluded map[string]bool) bool {
	changed := false
	for _, r := range manifest.ItemRoutes {
		field := r.field()
		_, conflict := unresolved[r.To][field]
		if conflict || excluded[r.From] || excluded[r.To] || taskTraceTeamBaseValue(merged[r.From], field) != "" {
			continue
		}
		final := taskTraceTeamBaseValue(merged[r.To], field)
		if final == "" {
			continue
		}
		var edits []TaskTraceTeamSnapshot
		for _, snapshot := range observed {
			if taskTraceTeamBaseValue(snapshot.Base[r.From], field) == "" ||
				!taskTraceTeamCan(manifest, r.From, r.Item, snapshot.Actor, true) ||
				!taskTraceTeamCan(manifest, r.To, r.Item, snapshot.Actor, true) {
				continue
			}
			edits = append(edits, snapshot)
		}
		if len(edits) > 0 && taskTraceTeamRememberAcceptedField(manifest, edits, r.From, field, taskTraceTeamCanonicalFieldValue(TaskTraceTeamTask{}, field, final)) {
			changed = true
		}
	}
	return changed
}

// Personal priority travels only inside this device's binding. The remote
// snapshots and the manifest always remain free of personal preferences.
func taskTraceRouteLocalPriorities(binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, current TaskTraceTeamSnapshot, held taskTraceHeldItems, pending map[string]bool) {
	tasks := taskTraceTeamTaskMap(current)
	var deferred map[string]bool
	for _, r := range manifest.ItemRoutes {
		// A held edit stays at its source until this device can import the
		// move. Moving its priority early loses it if the item moves back.
		if list := held[r.From]; list != nil && list.local[r.Item] != "" {
			continue
		}
		old := taskTraceTeamOutstandingPriorityKey(r.From, r.Item)
		priority, ok := binding.OutstandingPriorities[old]
		if !ok || (!binding.DeferredPriorities[old] && taskTraceTeamBaseValue(binding.Base[r.From], r.field()) == "") {
			continue
		}
		// A hidden destination cannot acquire a local baseline yet. Remember
		// the verified source while its row disappears, so the next pull can
		// follow a redirected route or keep the priority if the move reverses.
		if pending[r.To] {
			if deferred == nil {
				deferred = map[string]bool{}
			}
			deferred[old] = true
			continue
		}
		if _, set := taskTraceTeamOutstandingPriorities(tasks[r.To].Outstanding)[r.Item]; !set {
			binding.OutstandingPriorities[taskTraceTeamOutstandingPriorityKey(r.To, r.Item)] = priority
		}
		delete(binding.OutstandingPriorities, old)
	}
	binding.DeferredPriorities = deferred
}

// Only the order seen on this device can be edited. Preserve the slots of
// items that are private or were added elsewhere while this client was away.
func taskTraceMergeItemOrder(shared []string, current, previous string) []string {
	if len(shared) < 2 || current == "" || previous == "" {
		return shared
	}
	_, after := taskTraceTeamOutstandingItems(current)
	_, before := taskTraceTeamOutstandingItems(previous)
	return taskTraceApplyOrderChanges(shared, before, after, nil)
}

func taskTraceApplyOrderChanges(shared, before, after []string, dragged map[string]bool) []string {
	if len(before) == 0 || slices.Equal(before, after) || slices.Equal(shared, after) {
		return shared
	}
	visible := make(map[string]bool, len(shared))
	for _, id := range shared {
		visible[id] = false
	}
	requested := make([]string, 0, len(after))
	for _, id := range after {
		if used, exists := visible[id]; exists && !used {
			requested = append(requested, id)
			visible[id] = true
		}
	}
	if len(requested) < 2 {
		return shared
	}

	// A deletion or ordinary append changes no existing order. An insertion
	// in the middle must move the new row, never the neighbor it precedes.
	index := make(map[string]int, len(before))
	for i, id := range before {
		index[id] = i + 1
	}
	last := 0
	for _, id := range requested {
		pos := index[id]
		if pos == 0 {
			last = len(before) + 1
			continue
		}
		if pos < last {
			return taskTraceReorderVisible(shared, requested, index, visible, dragged)
		}
		last = pos
	}
	return shared
}

// A swap alone cannot say which neighbor moved. Keep explicit drag
// receipts only for rows that still cross another surviving row. Two
// local drags can cancel, leaving a stale receipt for the first one.
func taskTraceOrderCrossings(before, after []string) map[string]bool {
	index := make(map[string]int, len(before))
	for i, id := range before {
		index[id] = i + 1
	}
	crossed := make(map[string]bool, len(after))
	high, low := 0, len(before)+1
	for _, id := range after {
		if pos := index[id]; pos != 0 {
			crossed[id] = pos < high
			high = max(high, pos)
		}
	}
	for i := len(after) - 1; i >= 0; i-- {
		id := after[i]
		if pos := index[id]; pos != 0 {
			crossed[id] = crossed[id] || pos > low
			low = min(low, pos)
		}
	}
	return crossed
}

// Stable rows form a longest increasing subsequence of original positions.
// Reinsert moved blocks next to the rows they crossed while keeping all
// stable rows in the order already published by the other writers.
func taskTraceReorderVisible(shared, requested []string, index map[string]int, visible, dragged map[string]bool) []string {
	tails := make([]int, 0, len(requested))
	ends := make([]int, 0, len(requested))
	previous := make([]int, len(requested))
	for i, id := range requested {
		pos := index[id]
		if pos == 0 || dragged[id] {
			continue
		}
		slot, _ := slices.BinarySearch(tails, pos)
		previous[i] = -1
		if slot > 0 {
			previous[i] = ends[slot-1]
		}
		if slot == len(tails) {
			tails = append(tails, pos)
			ends = append(ends, i)
		} else {
			tails[slot], ends[slot] = pos, i
		}
	}
	if len(ends) == 0 {
		if len(dragged) > 0 {
			// All anchors moved. Fall back to the ordinary sequence comparison.
			return taskTraceReorderVisible(shared, requested, index, visible, nil)
		}
		return shared
	}
	// A downwards drag belongs after the last row it crossed. Tying it to
	// the next untouched row lets a concurrent move of that row carry it
	// along (ABCDEF -> BCADEF, ABCFDE must merge as BCAFDE, not BCFADE).
	type anchor struct{ before, after []string }
	anchors := make(map[string]*anchor, len(ends))
	end := len(requested)
	var right *anchor
	for i := ends[len(ends)-1]; i >= 0; i = previous[i] {
		left := &anchor{}
		anchors[requested[i]] = left
		block := requested[i+1 : end]
		if right == nil || slices.ContainsFunc(block, func(id string) bool {
			return index[id] > 0 && index[id] < index[requested[i]]
		}) {
			left.after = block
		} else {
			right.before = block
		}
		right, end = left, i
	}
	right.before = requested[:end]
	merged := make([]string, 0, len(requested))
	for _, id := range shared {
		if at := anchors[id]; at != nil {
			merged = append(merged, at.before...)
			merged = append(merged, id)
			merged = append(merged, at.after...)
		}
	}
	ordered := slices.Clone(shared)
	for i, id := range shared {
		if visible[id] && len(merged) > 0 {
			ordered[i], merged = merged[0], merged[1:]
		}
	}
	return ordered
}

// A move can leave an obsolete, read-only ACL at its original address.
// Project an edit saved before the move onto the current writable item. Use
// the same trusted baseline as the per-item hold, never a recovered replica.
func taskTraceResumeGrantedRoutes(local *TaskTraceTeamSnapshot, previous *TaskTraceTeamSnapshot, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest) taskTraceResumedRoutes {
	if len(manifest.ItemRoutes) == 0 || previous == nil || taskTraceTeamMembersEqual(manifest.Owner, local.Actor) {
		return nil
	}
	var resumed taskTraceResumedRoutes
	var tasks map[string]*TaskTraceTeamTask
	var old map[string]TaskTraceTeamTask
	for _, r := range manifest.ItemRoutes {
		if !r.canResume(manifest, local.Actor) || taskTraceTeamBaseValue(local.Base[r.From], r.field()) == "" {
			continue
		}
		if tasks == nil {
			if !taskTraceReconnectIdentity(previous, binding, local.Actor, local.DeviceID) ||
				binding.LastSnapshotHash == "" || taskTraceTeamSnapshotHash(*previous) != binding.LastSnapshotHash {
				return nil
			}
			tasks = make(map[string]*TaskTraceTeamTask, len(local.Tasks))
			for i := range local.Tasks {
				tasks[local.Tasks[i].NodeID] = &local.Tasks[i]
			}
			old = taskTraceTeamTaskMap(*previous)
		}
		source, target := tasks[r.From], tasks[r.To]
		prior, known := old[r.From]
		if source == nil || target == nil || !known || taskTraceTeamFieldValue(*source, r.field()) == "" {
			continue
		}
		list := taskTraceHoldListChanges(*source, prior, local.Base[r.From], []string{r.Item})
		if list.local[r.Item] == "" {
			continue
		}
		if r.project(local, manifest, tasks) {
			r.shiftBase(local.Base)
		}
		if taskTraceTeamFieldValue(*source, r.field()) != "" {
			// An independently edited copy exists at both ends.
			continue
		}
		resumed = append(resumed, list.relocate(source, target, local.Actor))
		// Permission filtering restores the last published source row. Keep
		// that unchanged value here too so it is not a fresh local removal.
		if value := taskTraceTeamFieldValue(prior, r.field()); value != "" {
			source.Outstanding = taskTraceOverlayItems(source.Outstanding, map[string]string{r.Item: value})
		}
	}
	return resumed
}

func (r taskTraceItemRoute) canResume(manifest *TaskTraceTeamManifest, actor string) bool {
	return r.From != r.To && r.Item != "" && len(manifest.Permissions[taskTraceTeamPermissionKey(r.To, r.Item)]) != 0 &&
		!taskTraceTeamCan(manifest, r.From, r.Item, actor, true) &&
		taskTraceTeamCan(manifest, r.From, r.Item, actor, false) &&
		taskTraceTeamCan(manifest, r.From, "", actor, true) &&
		taskTraceTeamCan(manifest, r.To, "", actor, true) &&
		taskTraceTeamCan(manifest, r.To, r.Item, actor, true)
}

type taskTraceResumedRoute struct {
	from, to string
	actor    string
	events   map[string]string
	files    []TaskTraceTeamAttachment
	target   []TaskTraceTeamAttachment
}

type taskTraceResumedRoutes []taskTraceResumedRoute

// Route only the writer's unpublished events and private attachments. Existing
// history and files used by other entries stay on the original task. Reflect
// the change locally in the merge transaction before rebuilding the snapshot.
func (list *taskTraceHeldList) relocate(source, target *TaskTraceTeamTask, actor string) taskTraceResumedRoute {
	plan := taskTraceResumedRoute{from: source.NodeID, to: target.NodeID, actor: actor, events: map[string]string{}}
	source.Comments = slices.DeleteFunc(source.Comments, func(event TaskTraceTeamComment) bool {
		prior, held := list.events[event.ID]
		if !held || prior.ID != "" || !taskTraceTeamMembersEqual(event.Author, actor) {
			return false
		}
		event.Body = taskTraceTeamCanonicalAttachmentPaths(event.Body, source.Attachments)
		plan.events[event.ID] = event.Body
		target.Comments = append(target.Comments, event)
		return true
	})
	files := source.Attachments
	list.protectFiles(source)
	for _, file := range source.Attachments {
		delete(list.files, file.ID)
	}
	for _, file := range files {
		if !list.files[file.ID] || file.localSource == nil {
			continue
		}
		plan.files = append(plan.files, file)
	}
	target.Attachments = taskTraceTeamMergeAttachmentMetadata(target.Attachments, plan.files)
	plan.target = target.Attachments
	return plan
}

// A second pending move can still exclude either endpoint. Do not change
// SQLite until the entire connected group has passed the move checks.
func (plans taskTraceResumedRoutes) apply(s *xorm.Session, binding *TaskTraceTeamBinding, pending map[string]bool, moves []taskTraceItemTransfer) error {
	if len(plans) == 0 {
		return nil
	}
	for {
		count := len(pending)
		for _, plan := range plans {
			if pending[plan.from] || pending[plan.to] {
				pending[plan.from], pending[plan.to] = true, true
			}
		}
		for _, move := range moves {
			for _, stop := range move.destinations() {
				if pending[move.from] || pending[stop] {
					move.hold(pending)
					break
				}
			}
		}
		if len(pending) == count {
			break
		}
	}
	for _, plan := range plans {
		if !pending[plan.from] {
			if err := plan.commit(s, binding); err != nil {
				return err
			}
		}
	}
	return nil
}

func (plan taskTraceResumedRoute) commit(s *xorm.Session, binding *TaskTraceTeamBinding) error {
	from, to := binding.NodeTasks[plan.from], binding.NodeTasks[plan.to]
	for _, file := range plan.files {
		if _, err := s.ID(file.SourceAttachmentID).Where("task_id = ?", from).Cols("task_id").Update(&TaskAttachment{TaskID: to}); err != nil {
			return err
		}
		delete(binding.LocalAttachments, taskTraceTeamLocalAttachmentKey(plan.from, file.ID))
		key := taskTraceTeamLocalAttachmentKey(plan.to, file.ID)
		if binding.LocalAttachments[key] == 0 {
			binding.LocalAttachments[key] = file.SourceAttachmentID
		}
	}
	if len(plan.events) == 0 {
		return nil
	}
	var rows []TaskComment
	if err := s.Where("task_id = ?", from).Find(&rows); err != nil {
		return err
	}
	for i := range rows {
		row := &rows[i]
		body, ok := plan.events[taskTraceTeamCommentID(binding.ShareID, plan.from, row, plan.actor)]
		if !ok {
			continue
		}
		row.TaskID = to
		row.Comment = taskTraceTeamRewriteAttachments(body, to, plan.target, binding)
		if _, err := s.ID(row.ID).NoAutoTime().Cols("task_id", "comment").Update(row); err != nil {
			return err
		}
	}
	return nil
}

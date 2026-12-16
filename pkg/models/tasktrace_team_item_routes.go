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
)

// The same item can be edited on a replica still looking at its old task.
// Forward only edits whose baseline contains the original ID: old lists may
// reuse a short ID on unrelated tasks. Routes contain no text or file data.
type taskTraceItemRoute struct {
	From string `json:"from"`
	To   string `json:"to"`
	Item string `json:"item"`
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

// Serialize location changes under the share lock. Moving from a stale
// source redirects earlier writers too, without forking their content.
// Flatten chains so moving back never builds a cycle.
func taskTraceCommitLocations(manifest *TaskTraceTeamManifest, moves []taskTraceItemTransfer, pending map[string]bool) bool {
	changed := false
	for _, m := range moves {
		if pending[m.from] || pending[m.to] {
			continue
		}
		key := taskTraceTeamPermissionKey(m.from, m.id)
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
		if taskTraceTeamBaseValue(manifest.Base[m.from], r.field()) == "" {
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

// Only the destination receives attachments referenced by the moved item.
// Canonicalize each local URL against its original task before combining
// metadata. Numeric attachment IDs are not portable between replicas.
func (r taskTraceItemRoute) project(snapshot *TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest, tasks map[string]*TaskTraceTeamTask) {
	source, target := tasks[r.From], tasks[r.To]
	if source == nil || r.From == r.To || r.Item == "" {
		return
	}
	if taskTraceTeamBaseValue(snapshot.Base[r.From], r.field()) == "" {
		return
	}
	items, order := taskTraceTeamOutstandingItems(source.Outstanding)
	value, exists := items[r.Item]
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
		if _, duplicate := other[r.Item]; duplicate {
			return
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
	for _, r := range manifest.ItemRoutes {
		r.project(snapshot, manifest, tasks)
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
		if taskTraceTeamCan(manifest, r.To, "", local.Actor, false) && taskTraceTeamCan(manifest, r.To, r.Item, local.Actor, true) {
			continue
		}
		prior := taskTraceTeamBaseValue(local.Base[r.From], r.field())
		if prior == "" {
			continue
		}
		task := tasks[r.From]
		value := taskTraceTeamFieldValue(task, r.field())
		if value != "" && taskTraceTeamCanonicalFieldValue(task, r.field(), value) != taskTraceTeamCanonicalFieldValue(task, r.field(), prior) {
			pending[r.From], pending[r.To] = true, true
			held = true
		}
	}
	return held
}

// Personal priority travels only inside this device's binding. The remote
// snapshots and the manifest always remain free of personal preferences.
func taskTraceRouteLocalPriorities(binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, current TaskTraceTeamSnapshot) {
	tasks := taskTraceTeamTaskMap(current)
	for _, r := range manifest.ItemRoutes {
		if taskTraceTeamBaseValue(binding.Base[r.From], r.field()) == "" {
			continue
		}
		old := taskTraceTeamOutstandingPriorityKey(r.From, r.Item)
		if priority, ok := binding.OutstandingPriorities[old]; ok {
			if _, set := taskTraceTeamOutstandingPriorities(tasks[r.To].Outstanding)[r.Item]; !set {
				binding.OutstandingPriorities[taskTraceTeamOutstandingPriorityKey(r.To, r.Item)] = priority
			}
			delete(binding.OutstandingPriorities, old)
		}
	}
}

// Incorporate the local drag only when this device changed its own order.
// Preserve the slots of items unseen by this writer (private or concurrent).
func taskTraceMergeItemOrder(shared []string, current, previous string) []string {
	if len(shared) < 2 || current == "" || previous == "" {
		return shared
	}
	items, after := taskTraceTeamOutstandingItems(current)
	old, before := taskTraceTeamOutstandingItems(previous)
	unchanged := make([]string, 0, len(after))
	for _, id := range before {
		if _, kept := items[id]; kept {
			unchanged = append(unchanged, id)
		}
	}
	for _, id := range after {
		if _, existed := old[id]; !existed {
			unchanged = append(unchanged, id)
		}
	}
	if slices.Equal(unchanged, after) {
		return shared
	}
	visible := make(map[string]bool, len(shared))
	for _, id := range shared {
		visible[id] = true
	}
	requested := make([]string, 0, len(after))
	for _, id := range after {
		if visible[id] {
			requested = append(requested, id)
			delete(visible, id)
		}
	}
	ordered := slices.Clone(shared)
	for i, id := range ordered {
		if _, ok := items[id]; ok && len(requested) > 0 {
			ordered[i], requested = requested[0], requested[1:]
		}
	}
	return ordered
}

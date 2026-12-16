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

// An item may become read-only between a local save and publication. Keep its
// private delta in SQLite, while the rest of the task continues to exchange
// progress, comments and independently writable items. This is a per-sync
// projection, never an extra copy of the task in the shared repository.
type taskTraceHeldList struct {
	local    map[string]string
	baseline map[string]string
	events   map[string]TaskTraceTeamComment
	files    map[string]bool
}

type taskTraceHeldItems map[string]*taskTraceHeldList

func taskTraceIsolateHeldItems(raw TaskTraceTeamSnapshot, previous *TaskTraceTeamSnapshot, binding *TaskTraceTeamBinding,
	manifest *TaskTraceTeamManifest, pending map[string]bool, moves []taskTraceItemTransfer, removed taskTraceRemovedViews) taskTraceHeldItems {
	if previous == nil || taskTraceTeamMembersEqual(manifest.Owner, raw.Actor) || !taskTraceReconnectIdentity(previous, binding, raw.Actor, raw.DeviceID) {
		return nil
	}
	// Never split the two halves of a move, revive a removed local view or
	// make any part of an unreadable pending task visible again.
	skip := map[string]bool{}
	for _, move := range moves {
		move.hold(skip)
	}

	restricted := map[string][]string{}
	for key := range manifest.Permissions {
		node, id, ok := strings.Cut(key, taskTraceTeamOutstandingPermissionSeparator)
		if !ok || skip[node] || removed[node] != nil || !taskTraceTeamCan(manifest, node, "", raw.Actor, true) || taskTraceTeamCan(manifest, node, id, raw.Actor, true) {
			continue
		}
		// A previously hidden item may coexist with a pending read-only
		// sibling. On a new revocation retain the full safety barrier.
		if !binding.DeniedRead[key] && !taskTraceTeamCan(manifest, node, id, raw.Actor, false) {
			skip[node] = true
			continue
		}
		restricted[node] = append(restricted[node], id)
	}
	if len(restricted) == 0 {
		return nil
	}
	held := taskTraceHeldItems{}
	old := taskTraceTeamTaskMap(*previous)
	for _, task := range raw.Tasks {
		node := task.NodeID
		prior, ok := old[node]
		if !ok || skip[node] || len(restricted[node]) == 0 {
			continue
		}
		list := taskTraceHoldListChanges(task, prior, raw.Base[node], restricted[node])
		if len(list.local) > 0 {
			// Never overlay even a previously hidden edit onto a readable list.
			if list.readable(manifest, node, raw.Actor) {
				held[node] = list
			} else {
				pending[node], skip[node] = true, true
			}
		}
	}
	if len(held) == 0 {
		return nil
	}
	if binding.LastSnapshotHash == "" || taskTraceTeamSnapshotHash(*previous) != binding.LastSnapshotHash {
		for node := range held {
			pending[node] = true
		}
		return nil
	}
	held.isolateRoutes(raw, old, manifest, pending, skip, removed)
	for node := range held {
		delete(pending, node)
	}
	return held
}

func (list *taskTraceHeldList) readable(manifest *TaskTraceTeamManifest, node, actor string) bool {
	for id := range list.local {
		if !taskTraceTeamCan(manifest, node, id, actor, false) {
			return false
		}
	}
	return true
}

func taskTraceHoldListChanges(task, prior TaskTraceTeamTask, base TaskTraceTeamBase, ids []string) *taskTraceHeldList {
	held := &taskTraceHeldList{local: map[string]string{}, baseline: map[string]string{}, events: map[string]TaskTraceTeamComment{}}
	node := task.NodeID
	local, _ := taskTraceTeamOutstandingItems(task.Outstanding)
	previous, _ := taskTraceTeamOutstandingItems(prior.Outstanding)
	original, _ := taskTraceTeamOutstandingItems(base.Outstanding)
	known := map[string]TaskTraceTeamComment{}
	for _, event := range prior.Comments {
		known[event.ID] = event
	}
	private := taskTraceRestrictedFiles{}
	changed := make(map[string]bool, len(ids))
	for _, id := range ids {
		field := "outstanding:" + id
		changed[id] = taskTraceTeamCanonicalFieldValue(task, field, local[id]) != taskTraceTeamCanonicalFieldValue(prior, field, previous[id])
	}
	// Scan history once even when many items in this task are read-only.
	for _, event := range task.Comments {
		id := taskTraceActivityItem(event.Body)
		if _, restricted := changed[id]; !restricted {
			continue
		}
		old, ok := known[event.ID]
		if ok && !old.Deleted && taskTraceTeamCanonicalHTML(taskTraceTeamCommentContent(old.Body), prior.Attachments) == taskTraceTeamCanonicalHTML(taskTraceTeamCommentContent(event.Body), task.Attachments) {
			continue
		}
		changed[id] = true
		held.events[event.ID] = old
		private.record(node, taskTraceTeamCanonicalAttachmentPaths(event.Body, task.Attachments))
	}
	for _, id := range ids {
		if !changed[id] {
			continue
		}
		held.local[id], held.baseline[id] = local[id], original[id]
		private.record(node, taskTraceTeamCanonicalAttachmentPaths(local[id], task.Attachments))
	}
	held.files = private[node]
	for _, file := range prior.Attachments {
		delete(held.files, file.ID)
	}
	return held
}

func taskTraceOverlayItems(body string, values map[string]string) string {
	items, order := taskTraceTeamOutstandingItems(body)
	for id, value := range values {
		if value == "" {
			delete(items, id)
		} else {
			items[id] = value
		}
	}
	return taskTraceTeamOutstandingHTML(items, order)
}

// Use the latest readable shared values on the wire. Keep both the original
// local baseline and the local row (including a pending deletion) off the wire.
// A later regrant can then detect a genuine concurrent change to this item.
func (held taskTraceHeldItems) protect(snapshot *TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest) {
	if len(held) == 0 {
		return
	}
	snapshot.Base = taskTraceTeamCopyBase(snapshot.Base)
	snapshot.Tasks = slices.Clone(snapshot.Tasks)
	for i := range snapshot.Tasks {
		task := &snapshot.Tasks[i]
		node := task.NodeID
		list := held[node]
		if list == nil {
			continue
		}
		allowed, _ := taskTraceTeamOutstandingItems(manifest.Base[node].Outstanding)
		published := map[string]string{}
		for id := range list.local {
			published[id] = allowed[id]
		}
		task.Outstanding = taskTraceOverlayItems(task.Outstanding, published)
		base := snapshot.Base[node]
		base.Outstanding = taskTraceOverlayItems(base.Outstanding, published)
		snapshot.Base[node] = base
		task.RemovedItems = slices.DeleteFunc(slices.Clone(task.RemovedItems), func(id string) bool { _, ok := list.local[id]; return ok })
		// Preserve the already published event rather than generating a
		// deletion if the user changed a previously published comment.
		comments := make([]TaskTraceTeamComment, 0, len(task.Comments))
		for _, event := range task.Comments {
			if old, blocked := list.events[event.ID]; blocked {
				if old.ID == "" {
					continue
				}
				event = old
			}
			comments = append(comments, event)
		}
		task.Comments = comments
		list.protectFiles(task)
	}
}

func (list *taskTraceHeldList) protectFiles(task *TaskTraceTeamTask) {
	if len(list.files) == 0 {
		return
	}
	node := task.NodeID
	shared := taskTraceRestrictedFiles{}
	record := func(body string) {
		shared.record(node, taskTraceTeamCanonicalAttachmentPaths(body, task.Attachments))
	}
	record(task.Description)
	record(task.Outstanding)
	for _, event := range task.Comments {
		record(event.Body)
	}
	task.Attachments = slices.DeleteFunc(slices.Clone(task.Attachments), func(file TaskTraceTeamAttachment) bool {
		return list.files[file.ID] && !shared[node][file.ID]
	})
}

// A blocked drag still protects its whole path. Only independent moves
// authorized at every stop can proceed beside a held sibling.
func (held taskTraceHeldItems) excludePending(pending map[string]bool) {
	for node := range held {
		if pending[node] {
			delete(held, node)
		}
	}
}

// An already committed move on a peer is not an unpublished local drag.
// Keep the writer's unsent item at its original location, and suppress just
// its public twin in this device's destination view. The wire still carries
// the authoritative destination value. A later grant can then project the
// original edit and its original baseline together.
func (held taskTraceHeldItems) isolateRoutes(raw TaskTraceTeamSnapshot, prior map[string]TaskTraceTeamTask, manifest *TaskTraceTeamManifest, pending, skip map[string]bool, removed taskTraceRemovedViews) {
	if len(manifest.ItemRoutes) == 0 || len(pending) == 0 {
		return
	}
	tasks := taskTraceTeamTaskMap(raw)
	var routes []taskTraceItemRoute
	for _, r := range manifest.ItemRoutes {
		if !pending[r.From] || !pending[r.To] || !r.withheld(raw, manifest, tasks[r.From]) {
			continue
		}
		// Do not hide an independent destination edit or infer deletion
		// from an absent task. Retain the full barrier for uncertain pairs.
		source := held[r.From]
		target, present := tasks[r.To]
		_, known := prior[r.To]
		if source == nil || source.local[r.Item] == "" || !present || !known || removed[r.To] != nil ||
			!taskTraceTeamCan(manifest, r.To, "", raw.Actor, true) ||
			!taskTraceTeamCan(manifest, r.To, r.Item, raw.Actor, false) ||
			taskTraceTeamFieldValue(target, r.field()) != "" || taskTraceTeamBaseValue(raw.Base[r.To], r.field()) != "" ||
			!r.knownDestination(manifest) {
			skip[r.From], skip[r.To] = true, true
		}
		routes = append(routes, r)
	}
	for {
		count := len(skip)
		for _, r := range routes {
			if skip[r.From] || skip[r.To] {
				skip[r.From], skip[r.To] = true, true
			}
		}
		if len(skip) == count {
			break
		}
	}
	for _, r := range routes {
		if skip[r.From] {
			delete(held, r.From)
			delete(held, r.To)
			continue
		}
		if held[r.To] == nil {
			held[r.To] = &taskTraceHeldList{local: map[string]string{}, baseline: map[string]string{}}
		}
		held[r.To].local[r.Item], held[r.To].baseline[r.Item] = "", ""
	}
}

// A committed deletion at the destination also identifies this route. The
// old address has its own removal receipt for the move, which is insufficient.
// Missing rows without a destination receipt still require the whole barrier.
func (r taskTraceItemRoute) knownDestination(manifest *TaskTraceTeamManifest) bool {
	base, exists := manifest.Base[r.To]
	if !exists {
		return false
	}
	return taskTraceTeamBaseValue(base, r.field()) != "" ||
		manifest.AcceptedFields[taskTraceRemovalCheckpoint(manifest.ShareID, r.To, r.Item)] == "removed"
}

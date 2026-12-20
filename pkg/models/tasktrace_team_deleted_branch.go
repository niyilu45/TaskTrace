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

	"code.vikunja.io/api/pkg/web"
	"xorm.io/xorm"
)

// A restore must bring the existing SQLite rows back before the local
// snapshot is built. Otherwise only the remote copy participates in the
// merge, overwriting edits saved locally just before the deletion arrived.
// Never adopt remote deletes here: the local snapshot still has to discover
// any newly created descendants before a parent disappears.
func taskTraceTeamPrepareRestores(s *xorm.Session, a web.Auth, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, actor, device string) ([]TaskTraceTeamSnapshot, error) {
	pending := false
	for node, state := range binding.TaskStates {
		if state.Deleted && binding.NodeTasks[node] != 0 {
			pending = true
			break
		}
	}
	recipient := !taskTraceTeamMembersEqual(manifest.Owner, actor)
	if !recipient {
		binding.RestoreParents = nil
	}
	if !pending && (!recipient || len(binding.NodeTasks) < 2) {
		return nil, nil
	}
	snapshots, err := taskTraceTeamReadSnapshots(binding)
	if err != nil {
		return nil, err
	}
	snapshots = slices.DeleteFunc(snapshots, func(snapshot TaskTraceTeamSnapshot) bool {
		return snapshot.DeviceID == device && taskTraceTeamMembersEqual(snapshot.Actor, actor)
	})
	states := taskTraceTeamTaskStatesFromSnapshots(binding, manifest, snapshots)
	restores := map[string]TaskTraceTeamTaskState{}
	for node, state := range states {
		if !state.Deleted && taskTraceTeamTaskDeleted(binding, node) {
			restores[node] = state
		}
	}
	if err := taskTraceTeamApplyStateRows(s, a, binding, restores, false); err != nil {
		return nil, err
	}
	for node, state := range restores {
		binding.TaskStates[node] = state
	}
	if recipient {
		if err := taskTraceTeamReceiveParents(s, binding, manifest, actor, snapshots, states); err != nil {
			return nil, err
		}
	}
	return snapshots, nil
}

// A child added concurrently may not have been on the deleting device.
// Follow the stored parent links, including soft-deleted ancestors, so a
// detached subtree cannot be published as an independent top-level task.
// Do not synthesize delete intents for those children: an explicit undo
// of the ancestor must restore them with all their local edits intact.
func taskTraceTeamSuspendedBranches(s *xorm.Session, binding *TaskTraceTeamBinding) (map[string]bool, error) {
	suspended := map[string]bool{}
	for node, state := range binding.TaskStates {
		if state.Deleted {
			suspended[node] = true
		}
	}
	if len(suspended) == 0 || len(binding.NodeTasks) == 0 {
		return suspended, nil
	}
	_, children, err := taskTraceTeamParentLinks(s, binding, true)
	if err != nil {
		return nil, err
	}
	queue := make([]string, 0, len(suspended))
	for node := range suspended {
		queue = append(queue, node)
	}
	for i := 0; i < len(queue); i++ {
		for _, child := range children[queue[i]] {
			if binding.incomingParents[child] != "" {
				continue // the owner's live branch moved before this deletion
			}
			if !suspended[child] {
				suspended[child] = true
				queue = append(queue, child)
			}
		}
	}
	return suspended, nil
}

// A parent can disappear while a member is publishing a deletion. The final
// snapshot must omit the entire branch, but discarding the deletion with it
// would let an offline replica bring that comment back on undo. Keep only the
// previously published events, without bodies, files or hidden task rows.
func taskTraceTeamKeepSuspendedDeletes(current, previous *TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest, suspended map[string]bool) {
	if previous == nil || (len(current.TaskStates) == 0 && len(previous.SuspendedDeletes) == 0) ||
		previous.ShareID != current.ShareID || previous.DeviceID != current.DeviceID ||
		!taskTraceTeamMembersEqual(previous.Actor, current.Actor) {
		return
	}
	save := func(node string, rows []TaskTraceTeamComment) {
		if !taskTraceTeamCan(manifest, node, "", current.Actor, true) {
			return
		}
		for _, row := range rows {
			if !taskTraceTeamSuspendedTombstone(row) {
				continue
			}
			if current.SuspendedDeletes == nil {
				current.SuspendedDeletes = map[string][]TaskTraceTeamComment{}
			}
			current.SuspendedDeletes[node] = append(current.SuspendedDeletes[node], row)
		}
	}
	for _, task := range previous.Tasks {
		if current.TaskStates[task.NodeID].Deleted || suspended[task.NodeID] {
			save(task.NodeID, task.Comments)
		}
	}
	if len(previous.SuspendedDeletes) == 0 {
		return
	}
	active := make(map[string]*TaskTraceTeamTask, len(current.Tasks))
	for i := range current.Tasks {
		active[current.Tasks[i].NodeID] = &current.Tasks[i]
	}
	for node, rows := range previous.SuspendedDeletes {
		task := active[node]
		if task == nil {
			// Only the final snapshot has the full suspended set. An interim
			// publication must keep events while deleted ancestors are hidden.
			if suspended == nil || suspended[node] {
				save(node, rows)
			}
			continue
		}
		if !taskTraceTeamCan(manifest, node, "", current.Actor, true) {
			continue
		}
		// The author is back online. Resume ordinary reconciliation without
		// mistaking an explicit subsequent restore for another deletion.
		ids := make(map[string]bool, len(task.Comments))
		for _, row := range task.Comments {
			ids[row.ID] = true
		}
		for _, row := range rows {
			if taskTraceTeamSuspendedTombstone(row) && !ids[row.ID] {
				task.Comments = append(task.Comments, row)
				ids[row.ID] = true
			}
		}
	}
}

func taskTraceTeamSuspendedTombstone(row TaskTraceTeamComment) bool {
	return row.Deleted && row.ID != "" && row.Body == "" && !row.Updated.IsZero()
}

// Use suspended events only as inputs to the comment merge, never to create
// a node, alter its fields or recover an attachment. Recheck write access when
// the branch is restored: the member could be offline or have lost access.
func taskTraceTeamResumeSuspendedDeletes(views []TaskTraceTeamSnapshot, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, excluded map[string]bool) []TaskTraceTeamSnapshot {
	var events TaskTraceTeamSnapshot
	for _, snapshot := range views {
		if snapshot.ShareID != binding.ShareID || snapshot.DeviceID == "" {
			continue
		}
		for node, rows := range snapshot.SuspendedDeletes {
			if excluded[node] || binding.NodeTasks[node] == 0 || taskTraceTeamTaskDeleted(binding, node) ||
				!taskTraceTeamCan(manifest, node, "", snapshot.Actor, true) {
				continue
			}
			task := TaskTraceTeamTask{NodeID: node}
			for _, row := range rows {
				if taskTraceTeamSuspendedTombstone(row) {
					task.Comments = append(task.Comments, row)
				}
			}
			if len(task.Comments) > 0 {
				events.Tasks = append(events.Tasks, task)
			}
		}
	}
	if len(events.Tasks) == 0 {
		return views
	}
	return append(views[:len(views):len(views)], events)
}

// The owner may delete a comment and its task before the next poll. Soft
// deleting a task keeps its comments intact, so compare their IDs exactly
// once, against the last committed publication. Never interpret a missing
// task, a removed local view or a copied actor file as a comment deletion.
func taskTraceTeamCaptureBranchDeletes(s *xorm.Session, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, current, previous *TaskTraceTeamSnapshot) error {
	if previous == nil || len(current.TaskStates) == 0 || !taskTraceTeamMembersEqual(current.Actor, manifest.Owner) ||
		binding.LastSnapshotHash == "" || !taskTraceReconnectIdentity(previous, binding, current.Actor, current.DeviceID) {
		return nil
	}
	verified := false
	for _, prior := range previous.Tasks {
		node := prior.NodeID
		state := current.TaskStates[node]
		id := binding.NodeTasks[node]
		if !state.Deleted || previous.TaskStates[node].Deleted || !taskTraceTeamMembersEqual(state.Actor, current.Actor) ||
			len(prior.Comments) == 0 || id == 0 || binding.DeniedRead[node] {
			continue
		}
		if !verified {
			if taskTraceTeamSnapshotHash(*previous) != binding.LastSnapshotHash {
				return nil
			}
			verified = true
		}
		var stored Task
		found, err := s.Unscoped().ID(id).Get(&stored)
		if err != nil {
			return err
		}
		if !found || stored.DeletedAt.IsZero() || stored.TaskTraceViewPruned || stored.TaskTraceHiddenBy != 0 {
			continue
		}
		rows, _, _, err := getAllCommentsForTasksWithoutPermissionCheck(s, []int64{id}, "", 0, 0, "asc")
		if err != nil {
			return err
		}
		present := make(map[string]bool, len(rows))
		for _, row := range rows {
			author := current.Actor
			if row.Author != nil && row.Author.Username != "" {
				author = row.Author.Username
			}
			present[taskTraceTeamCommentID(binding.ShareID, node, row, author)] = true
		}
		for _, old := range prior.Comments {
			if old.Deleted || old.ID == "" || present[old.ID] {
				continue
			}
			if taskTraceDiscussionBody(old.Body) {
				old.Edits = old.Edits.next(current.DeviceID)
			}
			old.Body = ""
			old.References = nil
			old.Deleted = true
			old.Updated = taskTraceNextCommentTime(old.Updated, state.Updated)
			if current.SuspendedDeletes == nil {
				current.SuspendedDeletes = map[string][]TaskTraceTeamComment{}
			}
			current.SuspendedDeletes[node] = append(current.SuspendedDeletes[node], old)
		}
	}
	return nil
}

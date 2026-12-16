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
	if !pending {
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
	if err := taskTraceTeamApplyStateRows(s, a, binding, restores); err != nil {
		return nil, err
	}
	for node, state := range restores {
		binding.TaskStates[node] = state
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
			if !suspended[child] {
				suspended[child] = true
				queue = append(queue, child)
			}
		}
	}
	return suspended, nil
}

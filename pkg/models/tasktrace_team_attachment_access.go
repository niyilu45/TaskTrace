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

import "slices"

// A user can have write access to a single item on a task they can only read.
// Uploads are staged first, before the editor submits the item. A standalone
// file is not authorized by an item grant, even if it was uploaded when the
// task was still writable. Only send the files used by writable items, plus
// data already published for the same node. Never alter the local files.
//
// visible contains the permission-filtered snapshots used by the importer.
// The final snapshot may include files that this reader downloaded during the
// current pass. Keep their local ID mappings so the next pass can distinguish
// them from new uploads and translate references correctly.
func taskTraceTeamProtectAttachments(current *TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest, previous *TaskTraceTeamSnapshot, visible ...TaskTraceTeamSnapshot) bool {
	if taskTraceTeamMembersEqual(manifest.Owner, current.Actor) {
		return false
	}
	var approved taskTraceRestrictedFiles
	withheld := false
	for i, task := range current.Tasks {
		node := task.NodeID
		if len(task.Attachments) == 0 || taskTraceTeamCan(manifest, node, "", current.Actor, true) {
			continue
		}
		if approved == nil {
			approved = taskTraceKnownAttachments(previous, visible)
		}
		denied := func(file TaskTraceTeamAttachment) bool { return !approved[node][file.ID] }
		// Ordinary read-only refreshes need no HTML parsing.
		if !slices.ContainsFunc(task.Attachments, denied) {
			continue
		}
		if taskTraceTeamCan(manifest, node, "", current.Actor, false) {
			items, _ := taskTraceTeamOutstandingItems(task.Outstanding)
			for id, body := range items {
				if taskTraceTeamCan(manifest, node, id, current.Actor, true) {
					approved.record(node, taskTraceTeamCanonicalAttachmentPaths(body, task.Attachments))
				}
			}
		}
		if !slices.ContainsFunc(task.Attachments, denied) {
			continue
		}
		if !withheld {
			current.Tasks = slices.Clone(current.Tasks)
			withheld = true
		}
		current.Tasks[i].Attachments = slices.DeleteFunc(slices.Clone(task.Attachments), denied)
	}
	return withheld
}

func taskTraceKnownAttachments(previous *TaskTraceTeamSnapshot, visible []TaskTraceTeamSnapshot) taskTraceRestrictedFiles {
	approved := taskTraceRestrictedFiles{}
	add := func(snapshot *TaskTraceTeamSnapshot) {
		for _, task := range snapshot.Tasks {
			for _, file := range task.Attachments {
				if approved[task.NodeID] == nil {
					approved[task.NodeID] = map[string]bool{}
				}
				approved[task.NodeID][file.ID] = true
			}
		}
	}
	if previous != nil {
		add(previous)
	}
	for i := range visible {
		add(&visible[i])
	}
	return approved
}

// Removing a task from this device may compact its local data. An attachment
// can be the only unsent change, without a corresponding text edit.
func taskTraceTeamRetainRemovedAttachments(removed taskTraceRemovedViews, pending map[string]bool, current *TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest, previous *TaskTraceTeamSnapshot) {
	if len(removed) == 0 {
		return
	}
	filtered := *current
	if !taskTraceTeamProtectAttachments(&filtered, manifest, previous) {
		return
	}
	for i, task := range current.Tasks {
		view := removed[task.NodeID]
		if view != nil && !view.TaskTraceViewPruned && len(task.Attachments) != len(filtered.Tasks[i].Attachments) {
			pending[task.NodeID] = true
		}
	}
}

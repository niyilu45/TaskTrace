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
	"fmt"
	"slices"
	"strings"
)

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

// A legacy read-only client can publish its entire attachment table, including
// files pasted into an unsaved draft. Trust its filtered content, not its file
// list. A real standalone upload made before downgrade has no body reference:
// record it under the same lock as the existing comment receipts. Store the
// namespaced keys in accepted_fields so older peers round-trip the receipts.
const taskTraceFileReceiptPrefix = "published-file:"

func taskTraceFileReceipt(group, device string, file TaskTraceTeamAttachment) string {
	// Local attachment numbers can change on a reinstall. The digest, name,
	// type and size must still match on this particular device and task.
	return taskTraceFileReceiptPrefix + group + ":" + taskTraceTeamVersion(fmt.Sprintf("%q/%q/%q/%q/%d",
		device, file.ID, file.Name, file.Mime, file.Size))
}

func taskTraceResetFileReceipts(manifest *TaskTraceTeamManifest, changed map[string]bool) {
	for key := range manifest.AcceptedFields {
		if suffix, ok := strings.CutPrefix(key, taskTraceFileReceiptPrefix); ok {
			group, _, _ := strings.Cut(suffix, ":")
			if _, reset := changed[group]; reset {
				delete(manifest.AcceptedFields, key)
			}
		}
	}
}

func taskTraceAcceptFiles(manifest *TaskTraceTeamManifest, group, device string, files []TaskTraceTeamAttachment) {
	for _, file := range files {
		if file.ID == "" {
			continue
		}
		if manifest.AcceptedFields == nil {
			manifest.AcceptedFields = map[string]string{}
		}
		manifest.AcceptedFields[taskTraceFileReceipt(group, device, file)] = "ok"
	}
}

// Call only after task fields, individual items and comments have been
// projected onto their readable/accepted values. A numeric URL from the
// shared base must never be resolved against an unrelated device's local IDs.
func taskTraceFilterPublishedFiles(manifest *TaskTraceTeamManifest, snapshot *TaskTraceTeamSnapshot, task *TaskTraceTeamTask, items map[string]string) {
	if len(task.Attachments) == 0 {
		return
	}
	node := task.NodeID
	refs := taskTraceRestrictedFiles{}
	refs.record(node, task.Description)
	refs.record(node, task.Outstanding)
	for id, value := range items {
		if strings.Contains(value, "/attachments/") && taskTraceTeamCan(manifest, node, id, snapshot.Actor, true) {
			refs.record(node, taskTraceTeamCanonicalAttachmentPaths(value, task.Attachments))
		}
	}
	for _, comment := range task.Comments {
		if !comment.Deleted && taskTraceActivityItem(comment.Body) == "" {
			refs.record(node, taskTraceTeamCanonicalAttachmentPaths(comment.Body, task.Attachments))
		}
	}
	group := ""
	if snapshot.DeviceID != "" && snapshot.ShareID != "" && snapshot.ShareID == manifest.ShareID {
		group = taskTraceCommentGrant(snapshot.ShareID, snapshot.Actor, node)
	}
	allowed := make([]TaskTraceTeamAttachment, 0, len(task.Attachments))
	for _, file := range task.Attachments {
		if refs[node][file.ID] || (group != "" && manifest.AcceptedFields[taskTraceFileReceipt(group, snapshot.DeviceID, file)] == "ok") {
			allowed = append(allowed, file)
		}
	}
	task.Attachments = allowed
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

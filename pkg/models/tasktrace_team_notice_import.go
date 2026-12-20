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

import "maps"

// An imported discussion may also be published through a second link to the
// same local task. The second link advances its own edit clock, so that clock
// alone cannot tell the import apart from an edit by the local user.
// Remember only the imported content digest until that link catches up.
func (state *taskTraceTeamState) trackImportedNotices(source *TaskTraceTeamBinding, local, final TaskTraceTeamSnapshot, excluded map[string]bool) {
	if state == nil || source == nil || len(state.Bindings) < 2 {
		return
	}
	nodes := make(map[int64]string, len(source.NodeTasks))
	for node, id := range source.NodeTasks {
		if id > 0 && !excluded[node] {
			nodes[id] = node
		}
	}
	var before, after map[string]TaskTraceTeamTask
	for i := range state.Bindings {
		target := &state.Bindings[i]
		if target.ShareID == source.ShareID || !target.Notify || target.LastSnapshotHash == "" {
			continue
		}
		for node, id := range target.NodeTasks {
			from, shared := nodes[id]
			if !shared {
				continue
			}
			if before == nil {
				before, after = taskTraceTeamTaskMap(local), taskTraceTeamTaskMap(final)
			}
			if task, ok := after[from]; ok {
				target.recordImportedNotices(node, before[from].Comments, task.Comments)
			}
		}
	}
}

func (binding *TaskTraceTeamBinding) recordImportedNotices(node string, before, after []TaskTraceTeamComment) {
	previous := make(map[string]string, len(before))
	for _, row := range before {
		if !row.Deleted {
			previous[row.ID] = row.Body
		}
	}
	for _, row := range after {
		if row.Deleted {
			delete(binding.ImportedNotices[node], row.ID)
			continue
		}
		if row.ID == "" || row.Body == previous[row.ID] {
			continue
		}
		binding.importedNoticeRows(node)[row.ID] = taskTraceTeamTokenHash(taskTraceTeamCommentContent(row.Body))
	}
	if len(binding.ImportedNotices[node]) == 0 {
		delete(binding.ImportedNotices, node)
	}
}

// Do this before computing the checkpoint generation. The pre-sync journal
// still holds the digests if this transaction rolls back.
func (binding *TaskTraceTeamBinding) consumeImportedNotices(final TaskTraceTeamSnapshot, excluded map[string]bool) {
	if len(binding.ImportedNotices) == 0 {
		return
	}
	for _, task := range final.Tasks {
		if !excluded[task.NodeID] {
			delete(binding.ImportedNotices, task.NodeID)
		}
	}
	for node := range binding.ImportedNotices {
		if binding.NodeTasks[node] == 0 || taskTraceTeamTaskDeleted(binding, node) {
			delete(binding.ImportedNotices, node)
		}
	}
}

// The next attempt may have already imported an edit through another link
// before it reaches a rolled-back binding. Keep those newer digests alongside
// the unconsumed ones in the journal, only for unchanged local task mappings.
func (binding *TaskTraceTeamBinding) restoreImportedNotices(current *TaskTraceTeamBinding) {
	for node, rows := range current.ImportedNotices {
		if binding.NodeTasks[node] == 0 || binding.NodeTasks[node] != current.NodeTasks[node] {
			continue
		}
		maps.Copy(binding.importedNoticeRows(node), rows)
	}
}

func (binding *TaskTraceTeamBinding) importedNoticeRows(node string) map[string]string {
	if binding.ImportedNotices == nil {
		binding.ImportedNotices = make(map[string]map[string]string)
	}
	if binding.ImportedNotices[node] == nil {
		binding.ImportedNotices[node] = make(map[string]string)
	}
	return binding.ImportedNotices[node]
}

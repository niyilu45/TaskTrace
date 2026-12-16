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
	"errors"
	"fmt"
	"os"

	"xorm.io/xorm"
)

// Keep only deletion events alongside the existing transaction journal. A
// copied repository may still have the deleted row, and the original actor
// file can disappear immediately after the first successful deletion sync.
func taskTraceReconnectDeleted(snapshot TaskTraceTeamSnapshot, excluded map[string]bool) map[string][]TaskTraceTeamComment {
	var deleted map[string][]TaskTraceTeamComment
	for _, task := range snapshot.Tasks {
		if excluded[task.NodeID] {
			continue
		}
		for _, comment := range task.Comments {
			if !comment.Deleted || comment.ID == "" {
				continue
			}
			if deleted == nil {
				deleted = make(map[string][]TaskTraceTeamComment)
			}
			comment.Body = ""
			comment.References = nil
			deleted[task.NodeID] = append(deleted[task.NodeID], comment)
		}
	}
	return deleted
}

func taskTraceReconnectJournal(s *xorm.Session, binding *TaskTraceTeamBinding, actor, device string) (*taskTraceTeamSyncJournal, error) {
	id := taskTraceTeamCheckpointID(binding.ShareID, actor, device)
	var journal taskTraceTeamSyncJournal
	if err := taskTraceTeamReadJSON(taskTraceTeamJournalPath(id), &journal); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if journal.ID != id || journal.Generation == "" || journal.Before.ShareID != binding.ShareID ||
		journal.Before.RootTaskID != binding.RootTaskID || journal.Before.Secret != binding.Secret ||
		!taskTraceTeamMembersEqual(journal.Before.Owner, binding.Owner) {
		return nil, errors.New("reconnection journal does not match this collaboration")
	}
	var committed TaskTraceTeamSyncCheckpoint
	found, err := s.ID(id).Get(&committed)
	if err != nil {
		return nil, err
	}
	if !found || committed.Generation != journal.Generation {
		// BeginSync owns recovery of an interrupted transaction.
		return nil, nil
	}
	journal.verifyLegacyPublication(binding)
	return &journal, nil
}

func taskTraceReconnectIdentity(snapshot *TaskTraceTeamSnapshot, binding *TaskTraceTeamBinding, actor, device string) bool {
	return snapshot != nil && snapshot.Schema == taskTraceTeamSchema && snapshot.ShareID == binding.ShareID &&
		snapshot.DeviceID == device && taskTraceTeamMembersEqual(snapshot.Actor, actor)
}

// The destination has already been authenticated and locked. Only use
// history that this installation actually observed, never a same-named
// actor file on a replacement share to infer a local deletion.
func taskTraceReconnectPrevious(journal *taskTraceTeamSyncJournal, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, actor, device string, published *TaskTraceTeamSnapshot, moving bool) (*TaskTraceTeamSnapshot, error) {
	if moving && journal != nil && taskTraceReconnectIdentity(journal.Previous, binding, actor, device) &&
		binding.LastSnapshotHash != "" && taskTraceTeamSnapshotHash(*journal.Previous) == binding.LastSnapshotHash {
		return journal.Previous, nil
	}
	// A just-copied destination can be the only surviving copy of the last
	// successful publication. Its contents, not the filename, must match
	// before its missing comments can count as local deletions.
	if published != nil && binding.LastSnapshotHash != "" && taskTraceTeamSnapshotHash(*published) == binding.LastSnapshotHash {
		return published, nil
	}
	var snapshot TaskTraceTeamSnapshot
	err := taskTraceTeamReadJSON(taskTraceTeamSnapshotPath(binding, actor, device), &snapshot)
	if err == nil {
		if !taskTraceReconnectIdentity(&snapshot, binding, actor, device) {
			return nil, errors.New("the original collaboration snapshot does not match this installation")
		}
		if binding.LastSnapshotHash != "" && taskTraceTeamSnapshotHash(snapshot) == binding.LastSnapshotHash {
			return &snapshot, nil
		}
	} else {
		// Only a failure to access the old path is recoverable. A malformed
		// file or a transient sharing violation must not count as empty data.
		var pathError *os.PathError
		var busy ErrTaskTraceTeamFileBusy
		if !os.IsNotExist(err) && (!moving || !errors.As(err, &pathError) || errors.As(err, &busy)) {
			return nil, fmt.Errorf("read original collaboration history before reconnecting: %w", err)
		}
	}
	return taskTraceReconnectDeleteReceipts(journal, binding, manifest, actor, device), nil
}

func taskTraceReconnectDeleteReceipts(journal *taskTraceTeamSyncJournal, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, actor, device string) *TaskTraceTeamSnapshot {
	if journal == nil || journal.PublishedHash == "" || journal.PublishedHash != binding.LastSnapshotHash {
		return nil
	}
	previous := &TaskTraceTeamSnapshot{Schema: taskTraceTeamSchema, ShareID: binding.ShareID, Actor: actor, DeviceID: device}
	for node, rows := range journal.ReconnectDeleted {
		if _, known := binding.Base[node]; !known || binding.NodeTasks[node] == 0 || binding.DeniedRead[node] ||
			!taskTraceTeamCan(manifest, node, "", actor, true) {
			continue
		}
		task := TaskTraceTeamTask{NodeID: node}
		for _, row := range rows {
			if row.Deleted && row.ID != "" {
				row.Body = ""
				row.References = nil
				task.Comments = append(task.Comments, row)
			}
		}
		if len(task.Comments) > 0 {
			previous.Tasks = append(previous.Tasks, task)
		}
	}
	if len(previous.Tasks) == 0 {
		return nil
	}
	return previous
}

// A destination may retain the manifest but not this device's actor file.
// A matching receipt proves that this device's prior value was already
// accepted there. Do not republish that stale value as a new local edit.
// Preserve the conservative fork comparison for unacknowledged fields.
func taskTraceReconnectMissingBase(binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, actor, device, node string) TaskTraceTeamBase {
	prior, known := binding.Base[node]
	if !known {
		return TaskTraceTeamBase{}
	}
	shared := manifest.Base[node]
	snapshot := TaskTraceTeamSnapshot{Actor: actor, DeviceID: device, Base: map[string]TaskTraceTeamBase{node: prior}}
	task := TaskTraceTeamTask{NodeID: node, Title: prior.Title, Description: prior.Description,
		Status: prior.Status, Done: prior.Done, PercentDone: taskTraceCompletionPointer(prior.PercentDone)}
	var result TaskTraceTeamBase
	for _, field := range []string{"title", "description", "status", "percent_done"} {
		value := taskTraceTeamBaseValue(prior, field)
		key, fingerprint := taskTraceTeamFieldReceipt(snapshot, task, field)
		if manifest.AcceptedFields[key] == fingerprint || value == taskTraceTeamBaseValue(shared, field) {
			taskTraceTeamSetBaseValue(&result, field, value)
		}
	}

	// Build each item's receipt in isolation instead of parsing the entire
	// checklist once per entry. The receipt only covers the selected field.
	items, order := taskTraceTeamOutstandingItems(prior.Outstanding)
	target, _ := taskTraceTeamOutstandingItems(shared.Outstanding)
	for _, id := range order {
		value := items[id]
		if value == target[id] {
			continue
		}
		task.Outstanding = taskTraceTeamOutstandingHTML(map[string]string{id: value}, nil)
		snapshot.Base[node] = TaskTraceTeamBase{Outstanding: task.Outstanding}
		key, fingerprint := taskTraceTeamFieldReceipt(snapshot, task, "outstanding:"+id)
		if manifest.AcceptedFields[key] == fingerprint {
			continue
		}
		removal := taskTraceRemovalCheckpoint(binding.ShareID, node, id)
		if target[id] == "" && manifest.AcceptedFields[removal] == "removed" {
			// The destination knows it removed this id but cannot prove it
			// observed this exact version. Represent the unknown common item
			// by its removal receipt in the *comparison baseline only*. An
			// empty baseline would auto-restore the item; using the old
			// endpoint's latest text would erase a separately synced edit.
			// The normal conflict offers only deletion and the actual edit.
			items[id] = `<span hidden data-tasktrace-removed-base="` + removal + `"></span>`
		} else {
			delete(items, id)
		}
	}
	result.Outstanding = taskTraceTeamOutstandingHTML(items, order)
	return result
}

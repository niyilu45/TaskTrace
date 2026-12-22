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
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"sort"
	"strings"
)

// Compare the values that were actually present when the conflict was
// shown. A resolution must not overwrite another device's unseen local edit.
func taskTraceTeamVersion(value string) string {
	hash := sha256.Sum256([]byte(value))
	return hex.EncodeToString(hash[:])
}

func taskTraceTeamComparedVersions(snapshots []TaskTraceTeamSnapshot, node, field, base, required string) []string {
	versions := []string{taskTraceTeamVersion(taskTraceTeamCanonicalFieldValue(TaskTraceTeamTask{}, field, base))}
	for _, snapshot := range snapshots {
		if required != "" && snapshot.ResolutionAcks[node+":"+field] != required {
			continue
		}
		task, ok := taskTraceTeamTaskMap(snapshot)[node]
		if !ok {
			continue
		}
		value := taskTraceTeamCanonicalFieldValue(task, field, taskTraceTeamFieldValue(task, field))
		if before, ok := snapshot.Base[node]; ok && taskTraceTeamCanonicalFieldValue(task, field, taskTraceTeamBaseValue(before, field)) == value {
			continue
		}
		versions = append(versions, taskTraceTeamVersion(value))
	}
	sort.Strings(versions)
	return slices.Compact(versions)
}

func (record taskTraceTeamResolutionRecord) unseenEdit(snapshot TaskTraceTeamSnapshot) bool {
	if len(record.Compared) == 0 {
		return false
	}
	task, ok := taskTraceTeamTaskMap(snapshot)[record.NodeID]
	if !ok {
		return false
	}
	field := record.Field
	current := taskTraceTeamCanonicalFieldValue(task, field, taskTraceTeamFieldValue(task, field))
	if before, ok := snapshot.Base[record.NodeID]; ok && taskTraceTeamCanonicalFieldValue(task, field, taskTraceTeamBaseValue(before, field)) == current {
		return false
	}
	return current != taskTraceTeamCanonicalFieldValue(TaskTraceTeamTask{}, field, record.Value) && !record.reviewed(snapshot, task, current)
}

// Apply a decision to the shared baseline once, independently of when each
// device acknowledges it. A later sync from a lagging device must never put
// its own older baseline back into the manifest.
func taskTraceTeamAcceptResolution(manifest *TaskTraceTeamManifest, base *TaskTraceTeamBase, key string, record taskTraceTeamResolutionRecord, snapshots []TaskTraceTeamSnapshot) bool {
	receipt := "resolution:" + key
	if manifest.AcceptedFields[receipt] == record.ID {
		return false
	}
	if manifest.AcceptedFields == nil {
		manifest.AcceptedFields = map[string]string{}
	}
	manifest.AcceptedFields[receipt] = record.ID

	if len(record.Compared) > 0 {
		taskTraceTeamSetBaseValue(base, record.Field, record.Value)
		return true
	}
	// Older installations did not track this receipt. An acknowledged peer
	// that already observed today's shared baseline is evidence of a later edit.
	current := taskTraceTeamCanonicalFieldValue(TaskTraceTeamTask{}, record.Field, taskTraceTeamBaseValue(*base, record.Field))
	for _, snapshot := range snapshots {
		if snapshot.ResolutionAcks[key] != record.ID {
			continue
		}
		prior, ok := snapshot.Base[record.NodeID]
		if !ok {
			continue
		}
		task := taskTraceTeamTaskMap(snapshot)[record.NodeID]
		if taskTraceTeamCanonicalFieldValue(task, record.Field, taskTraceTeamBaseValue(prior, record.Field)) == current {
			return true
		}
	}
	taskTraceTeamSetBaseValue(base, record.Field, record.Value)
	return true
}

func taskTraceTeamFieldReceipt(snapshot TaskTraceTeamSnapshot, task TaskTraceTeamTask, field string) (key, fingerprint string) {
	identity := sha256.Sum256([]byte(strings.Join([]string{strings.ToLower(snapshot.Actor), snapshot.DeviceID, task.NodeID, field}, "\x00")))
	base, exists := snapshot.Base[task.NodeID]
	baseValue := "missing"
	if exists {
		baseValue = "present:" + taskTraceTeamCanonicalFieldValue(task, field, taskTraceTeamBaseValue(base, field))
	}
	value := taskTraceTeamCanonicalFieldValue(task, field, taskTraceTeamFieldValue(task, field))
	return hex.EncodeToString(identity[:]), taskTraceTeamVersion(baseValue + "\x00" + value)
}

func taskTraceTeamAcknowledgeSnapshots(snapshots []TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest, previousLocal ...*TaskTraceTeamSnapshot) []TaskTraceTeamSnapshot {
	var previous *TaskTraceTeamSnapshot
	var previousTasks map[string]TaskTraceTeamTask
	if len(previousLocal) > 0 && previousLocal[0] != nil {
		previous = previousLocal[0]
		previousTasks = taskTraceTeamTaskMap(*previous)
	}
	result := make([]TaskTraceTeamSnapshot, 0, len(snapshots))
	for _, original := range snapshots {
		snapshot := original
		snapshot.Base = taskTraceTeamCopyBase(original.Base)
		for _, task := range original.Tasks {
			fields := []string{"title", "description", "status", "percent_done"}
			ids := map[string]bool{}
			for _, body := range []string{task.Outstanding, original.Base[task.NodeID].Outstanding, manifest.Base[task.NodeID].Outstanding} {
				items, _ := taskTraceTeamOutstandingItems(body)
				for id := range items {
					ids[id] = true
				}
			}
			for id := range ids {
				fields = append(fields, "outstanding:"+id)
			}
			for _, field := range fields {
				key, fingerprint := taskTraceTeamFieldReceipt(original, task, field)
				accepted := manifest.AcceptedFields[key]
				if accepted != fingerprint {
					// A legacy writer can omit its baseline on the next publish.
					// Recognize only this device's exact previously synchronized
					// value, never infer that its old row is a fresh edit.
					if _, known := original.Base[task.NodeID]; known || accepted == "" {
						continue
					}
					value := taskTraceTeamCanonicalFieldValue(task, field, taskTraceTeamFieldValue(task, field))
					fingerprint = taskTraceTeamVersion("present:" + value + "\x00" + value)
					if accepted != fingerprint {
						continue
					}
				}
				// An identical transition (e.g. reopen, complete, reopen) is
				// new if this device published a different state in between.
				if previous != nil && original.DeviceID == previous.DeviceID && strings.EqualFold(original.Actor, previous.Actor) {
					if prior, ok := previousTasks[task.NodeID]; ok {
						if _, old := taskTraceTeamFieldReceipt(*previous, prior, field); old != fingerprint {
							delete(manifest.AcceptedFields, key)
							continue
						}
					}
				}
				base, exists := snapshot.Base[task.NodeID]
				if !exists {
					base = manifest.Base[task.NodeID]
					base.inferred = true
				}
				taskTraceTeamSetBaseValue(&base, field, taskTraceTeamFieldValue(task, field))
				snapshot.Base[task.NodeID] = base
			}
		}
		result = append(result, snapshot)
	}
	return result
}

func taskTraceTeamRememberAcceptedField(manifest *TaskTraceTeamManifest, snapshots []TaskTraceTeamSnapshot, node, field, accepted string) bool {
	changed := false
	for _, snapshot := range snapshots {
		for _, task := range snapshot.Tasks {
			if task.NodeID != node {
				continue
			}
			current := taskTraceTeamCanonicalFieldValue(task, field, taskTraceTeamFieldValue(task, field))
			if current != accepted && !taskTraceItemDeltaAccepted(snapshot, task, field, current, accepted) {
				continue
			}
			// Polling after deletion is not a second delete. Preserve the
			// last actual removal so a later undo can prove its baseline.
			if accepted == "" && strings.HasPrefix(field, "outstanding:") && taskTraceTeamBaseValue(snapshot.Base[node], field) == "" {
				continue
			}
			key, fingerprint := taskTraceTeamFieldReceipt(snapshot, task, field)
			if manifest.AcceptedFields[key] == fingerprint {
				continue
			}
			if manifest.AcceptedFields == nil {
				manifest.AcceptedFields = map[string]string{}
			}
			manifest.AcceptedFields[key] = fingerprint
			changed = true
		}
	}
	return changed
}

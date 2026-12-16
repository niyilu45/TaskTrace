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

	"xorm.io/xorm"
)

// A deletion belongs to the item, not to the editable line in the activity
// feed. Commit the pending removal with the local list mutation. Use a
// disjoint key space in the existing sync checkpoints and keep no item text.
func taskTraceRemovalPrefix(share string) string {
	return "item:" + taskTraceTeamVersion(share)[:20] + ":"
}
func taskTraceRemovalCheckpoint(share, node, id string) string {
	return taskTraceRemovalPrefix(share) + taskTraceTeamVersion(node + "\x00" + id)[:36]
}

func taskTraceQueueItemRemovals(s *xorm.Session, taskID int64, removed []string) error {
	if len(removed) == 0 || !taskTraceTeamEnabled() {
		return nil
	}
	state, err := taskTraceTeamLoadState()
	if err != nil {
		return err
	}
	for i := range state.Bindings {
		binding := &state.Bindings[i]
		node := taskTraceTeamNodeForTask(binding, taskID)
		if node == "" {
			continue
		}
		before, _ := taskTraceTeamOutstandingItems(binding.Base[node].Outstanding)
		for _, id := range removed {
			if _, ok := before[id]; !ok {
				continue
			}
			key := taskTraceRemovalCheckpoint(binding.ShareID, node, id)
			if err := taskTraceDropRemovalCheckpoint(s, key); err != nil {
				return err
			}
			if _, err := s.Insert(&TaskTraceTeamSyncCheckpoint{ID: key, Generation: taskTraceTeamVersion(before[id])[:32]}); err != nil {
				return err
			}
		}
	}
	return nil
}

func taskTraceDropRemovalCheckpoint(s *xorm.Session, key string) error {
	_, err := s.ID(key).Delete(&TaskTraceTeamSyncCheckpoint{})
	return err
}

// Look up pending removals once per share. In particular, do not issue a
// query for each missing item on a device with limited read access.
func taskTraceCollectItemRemovals(s *xorm.Session, snapshot *TaskTraceTeamSnapshot) error {
	var pending []TaskTraceTeamSyncCheckpoint
	if err := s.Where("id LIKE ?", taskTraceRemovalPrefix(snapshot.ShareID)+"%").Find(&pending); err != nil {
		return err
	}
	if len(pending) == 0 {
		return nil
	}
	generations := make(map[string]string, len(pending))
	for _, row := range pending {
		generations[row.ID] = row.Generation
	}
	for i := range snapshot.Tasks {
		task := &snapshot.Tasks[i]
		base := snapshot.Base[task.NodeID].Outstanding
		if base == "" {
			continue
		}
		previous, order := taskTraceTeamOutstandingItems(base)
		current, _ := taskTraceTeamOutstandingItems(task.Outstanding)
		for _, id := range order {
			key := taskTraceRemovalCheckpoint(snapshot.ShareID, task.NodeID, id)
			generation, ok := generations[key]
			if !ok {
				continue
			}
			// A local undo before first publication cancels the request. Never
			// apply an old checkpoint to a different incarnation of the item.
			if _, present := current[id]; present || generation != taskTraceTeamVersion(previous[id])[:32] {
				if err := taskTraceDropRemovalCheckpoint(s, key); err != nil {
					return err
				}
				continue
			}
			task.RemovedItems = append(task.RemovedItems, id)
		}
	}
	return nil
}

// Shared receipts survive activity cleanup, changes to the deleting member's
// permissions, and offline devices that still have the previous list. Clear
// the receipt when a real edit (including undo) restores this exact item.
func taskTraceRememberItemRemovals(manifest *TaskTraceTeamManifest, node, after string) {
	taskTraceRememberItemChanges(manifest, node, manifest.Base[node].Outstanding, after)
}

func taskTraceRememberItemChanges(manifest *TaskTraceTeamManifest, node, before, after string) {
	if before == after {
		return
	}
	old, _ := taskTraceTeamOutstandingItems(before)
	items, _ := taskTraceTeamOutstandingItems(after)
	for id := range old {
		if _, kept := items[id]; kept {
			continue
		}
		if manifest.AcceptedFields == nil {
			manifest.AcceptedFields = map[string]string{}
		}
		manifest.AcceptedFields[taskTraceRemovalCheckpoint(manifest.ShareID, node, id)] = "removed"
	}
	for id := range items {
		if _, existed := old[id]; !existed {
			delete(manifest.AcceptedFields, taskTraceRemovalCheckpoint(manifest.ShareID, node, id))
		}
	}
}

func taskTraceItemRemovalRequested(task TaskTraceTeamTask, snapshot TaskTraceTeamSnapshot, id string) bool {
	return slices.Contains(task.RemovedItems, id) && taskTraceTeamBaseValue(snapshot.Base[task.NodeID], "outstanding:"+id) != ""
}

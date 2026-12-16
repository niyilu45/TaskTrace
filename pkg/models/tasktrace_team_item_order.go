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
	"time"

	"xorm.io/xorm"
)

// A swap of adjacent rows does not tell us which row was dragged. Keep one
// local receipt per explicitly dragged row until publication, so a grant
// withdrawn after saving applies to the correct item. No checklist content
// or private order goes into the shared repository.
func taskTraceOrderPrefix(share string) string {
	return "sort:" + taskTraceTeamVersion(share)[:16] + ":"
}

func taskTraceOrderNode(node string) string {
	return taskTraceTeamVersion(node)[:16] + ":"
}

// Use the net drag since the last sync. Moving the row back or undoing
// an unpublished drag must remove its receipt, even after a restart.
func taskTraceOrderAnchor(before, next []string, id string) (string, string) {
	from, to := slices.Index(before, id), slices.Index(next, id)
	if from < 0 || to < 0 {
		return "", ""
	}
	original := make(map[string]int, len(before))
	for i, key := range before {
		original[key] = i
	}
	for i := to - 1; i >= 0; i-- {
		if pos, ok := original[next[i]]; ok && pos > from {
			return "A", next[i]
		}
	}
	for _, key := range next[to+1:] {
		if pos, ok := original[key]; ok && pos < from {
			return "B", key
		}
	}
	return "", ""
}

func taskTraceQueueOrderChange(s *xorm.Session, taskID int64, id string, next []string) error {
	if !taskTraceTeamEnabled() {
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
		key := taskTraceOrderPrefix(binding.ShareID) + taskTraceOrderNode(node) + taskTraceTeamVersion(id)[:24]
		if err := taskTraceDropRemovalCheckpoint(s, key); err != nil {
			return err
		}
		_, before := taskTraceTeamOutstandingItems(binding.Base[node].Outstanding)
		side, neighbor := taskTraceOrderAnchor(before, next, id)
		if neighbor == "" {
			continue
		}
		// The generation column is 36 bytes. Time orders multiple held drags,
		// uppercase is fresh, lowercase is awaiting a renewed grant.
		row := TaskTraceTeamSyncCheckpoint{
			ID:         key,
			Generation: fmt.Sprintf("%016x%s%s", time.Now().UnixNano(), side, taskTraceTeamVersion(neighbor)[:19]),
		}
		if _, err := s.Insert(&row); err != nil {
			return err
		}
	}
	return nil
}

func (snap *taskTraceUndoCapture) queueOrderUndo(s *xorm.Session) error {
	for _, row := range snap.Before.Parts["comments"] {
		body := taskTraceUndoString(row, "Comment")
		if taskTraceTeamIsOutstanding(body) {
			_, order := taskTraceTeamOutstandingItems(body)
			return taskTraceQueueOrderChange(s, snap.TaskID, snap.OutstandingID, order)
		}
	}
	return nil
}

// Several drags may land after the same row. Applying them in click
// order reverses the block. At the first loss of access, anchor each such
// block to a stationary neighbor and replay from its far end first.
func taskTraceOrderBlocks(rows map[string]TaskTraceTeamSyncCheckpoint, order []string) {
	sequence := time.Now().UnixNano()
	for i := 0; i < len(order); {
		start := i
		for i < len(order) && rows[order[i]].ID != "" {
			i++
		}
		if i-start > 1 {
			after := i == len(order) || (start > 0 && rows[order[start]].Generation[16] == 'A')
			if start == 0 && i == len(order) {
				// No stationary row. Keep the first one as the pivot.
				start++
			}
			for j := start; j < i; j++ {
				key, side, anchor := order[j], "b", i
				if after {
					key, side, anchor = order[i-1-(j-start)], "a", start-1
				}
				row := rows[key]
				row.Generation = fmt.Sprintf("%016x%s%s", sequence, side, taskTraceTeamVersion(order[anchor])[:19])
				rows[key] = row
				sequence++
			}
		}
		i++
	}
}

func taskTraceParkOrders(s *xorm.Session, fresh map[string]TaskTraceTeamSyncCheckpoint, current string) error {
	if len(fresh) > 1 {
		_, order := taskTraceTeamOutstandingItems(current)
		taskTraceOrderBlocks(fresh, order)
	}
	for _, row := range fresh {
		row.Generation = strings.ToLower(row.Generation)
		if _, err := s.ID(row.ID).Cols("generation").Update(&row); err != nil {
			return err
		}
	}
	return nil
}

type taskTraceOrderChanges map[string][]TaskTraceTeamSyncCheckpoint

func taskTraceLoadOrderChanges(s *xorm.Session, share string) (taskTraceOrderChanges, error) {
	prefix := taskTraceOrderPrefix(share)
	var rows []TaskTraceTeamSyncCheckpoint
	if err := s.Where("id LIKE ?", prefix+"%").Asc("generation", "id").Find(&rows); err != nil || len(rows) == 0 {
		return nil, err
	}
	out := taskTraceOrderChanges{}
	for _, row := range rows {
		if len(row.ID) != len(prefix)+17+24 || len(row.Generation) != 36 || !strings.ContainsAny(row.Generation[16:17], "aAbB") {
			return nil, fmt.Errorf("invalid pending row order %q", row.ID)
		}
		node := row.ID[len(prefix) : len(prefix)+17]
		out[node] = append(out[node], row)
	}
	return out, nil
}

func (orders taskTraceOrderChanges) merge(s *xorm.Session, manifest *TaskTraceTeamManifest, node, actor string, shared []string, items map[string]string, current, baseline string) ([]string, bool, error) {
	canWrite := taskTraceTeamCan(manifest, node, "", actor, true)
	var receipts []TaskTraceTeamSyncCheckpoint
	if len(orders) > 0 {
		receipts = orders[taskTraceOrderNode(node)]
	}
	if len(receipts) == 0 {
		if canWrite {
			shared = taskTraceMergeItemOrder(shared, current, baseline)
		}
		return shared, false, nil
	}
	keys := make(map[string]string, len(items))
	for id := range items {
		hash := taskTraceTeamVersion(id)
		keys[hash[:24]], keys[hash[:19]] = id, id
	}
	held := map[string]bool{}
	fresh := map[string]TaskTraceTeamSyncCheckpoint{}
	var resumed []TaskTraceTeamSyncCheckpoint
	for _, row := range receipts {
		id := keys[row.ID[len(row.ID)-24:]]
		neighbor := keys[row.Generation[17:]]
		if id != "" {
			parked := row.Generation[16] == 'a' || row.Generation[16] == 'b'
			if !canWrite || !taskTraceTeamCan(manifest, node, id, actor, true) {
				held[id] = true
				if !parked {
					fresh[id] = row
				}
				continue
			}
			if parked && neighbor != "" {
				resumed = append(resumed, row)
			}
		}
		// Drop completed drags and never reinsert a deleted row or its anchor.
		if err := taskTraceDropRemovalCheckpoint(s, row.ID); err != nil {
			return nil, false, err
		}
	}
	if err := taskTraceParkOrders(s, fresh, current); err != nil {
		return nil, false, err
	}
	if canWrite {
		_, before := taskTraceTeamOutstandingItems(baseline)
		_, after := taskTraceTeamOutstandingItems(current)
		after = slices.DeleteFunc(after, func(id string) bool { return held[id] })
		shared = taskTraceApplyOrderChanges(shared, before, after)
	}
	if len(resumed) > 0 {
		taskTraceResumeVisibleOrders(shared, resumed, keys, manifest, node, actor)
	}
	return shared, len(held) > 0, nil
}

// A late grant may arrive after the list has changed. As for a live drag,
// leave every slot the member cannot see untouched, including hidden rows
// between the dragged row and its destination.
func taskTraceResumeVisibleOrders(shared []string, resumed []TaskTraceTeamSyncCheckpoint, keys map[string]string, manifest *TaskTraceTeamManifest, node, actor string) {
	var visible []string
	var slots []int
	for i, id := range shared {
		if taskTraceTeamCan(manifest, node, id, actor, false) {
			visible = append(visible, id)
			slots = append(slots, i)
		}
	}
	for _, row := range resumed {
		id := keys[row.ID[len(row.ID)-24:]]
		neighbor := keys[row.Generation[17:]]
		visible = taskTraceResumeOrder(visible, id, neighbor, row.Generation[16] == 'a')
	}
	for i, at := range slots {
		shared[at] = visible[i]
	}
}

func taskTraceResumeOrder(order []string, id, neighbor string, after bool) []string {
	from, to := slices.Index(order, id), slices.Index(order, neighbor)
	if from < 0 || to < 0 || from == to {
		return order
	}
	if after {
		to++
	}
	if from < to {
		to--
	}
	if from == to {
		return order
	}
	order = slices.Delete(order, from, from+1)
	return slices.Insert(order, to, id)
}

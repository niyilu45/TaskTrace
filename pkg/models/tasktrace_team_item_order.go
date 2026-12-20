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
		if i > start {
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

type taskTraceOrderGrants struct {
	keys   map[string]string
	held   map[string]bool
	fresh  map[string]TaskTraceTeamSyncCheckpoint
	parked []TaskTraceTeamSyncCheckpoint
}

func (g *taskTraceOrderGrants) item(row TaskTraceTeamSyncCheckpoint) string {
	return g.keys[row.ID[len(row.ID)-24:]]
}

// Map each old anchor to the closest still-visible stationary row in
// either direction, once per affected task rather than once per drag.
// Only IDs are consulted. No hidden or deleted content can be restored.
func taskTraceOrderNeighbors(before []string, available map[string]bool) map[string]string {
	replacements := map[string]string{}
	adjacent := ""
	for _, id := range before {
		hash := taskTraceTeamVersion(id)[:19]
		if available[id] {
			adjacent = "a" + hash
		} else if adjacent != "" {
			replacements["a"+hash], replacements["b"+hash] = adjacent, adjacent
		}
	}
	adjacent = ""
	for i := len(before) - 1; i >= 0; i-- {
		id := before[i]
		hash := taskTraceTeamVersion(id)[:19]
		if available[id] {
			adjacent = "b" + hash
		} else if adjacent != "" {
			replacements["b"+hash] = adjacent
			if replacements["a"+hash] == "" {
				replacements["a"+hash] = adjacent
			}
		}
	}
	return replacements
}

// A block is replayed from the outside towards its anchor. If one of
// the closer rows has just been published, use it as the new boundary
// for the still-pending rows beyond it, including after a restart.
func (g *taskTraceOrderGrants) split() {
	next := map[string]string{}
	for i := len(g.parked) - 1; i >= 0; i-- {
		row := &g.parked[i]
		id := g.item(*row)
		group := row.Generation[16:]
		if !g.held[id] {
			next[group] = taskTraceTeamVersion(id)[:19]
		} else if target := next[group]; target != "" {
			row.Generation = row.Generation[:17] + target
		}
	}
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
	g := taskTraceOrderGrants{
		keys:  make(map[string]string, len(items)*2),
		held:  map[string]bool{},
		fresh: map[string]TaskTraceTeamSyncCheckpoint{},
	}
	for id := range items {
		hash := taskTraceTeamVersion(id)
		g.keys[hash[:24]], g.keys[hash[:19]] = id, id
	}
	_, before := taskTraceTeamOutstandingItems(baseline)
	_, after := taskTraceTeamOutstandingItems(current)
	crossed := taskTraceOrderCrossings(before, after)
	dragged := make(map[string]bool, len(receipts))
	for _, row := range receipts {
		id := g.item(row)
		deferred := row.Generation[16] == 'a' || row.Generation[16] == 'b'
		// After a permission loss the local list already shows the shared
		// order. Only a fresh receipt can be retired as a canceled drag.
		moved, known := crossed[id]
		if id != "" && (deferred || !known || moved) {
			if deferred {
				g.parked = append(g.parked, row)
			}
			if !canWrite || !taskTraceTeamCan(manifest, node, id, actor, true) {
				g.held[id] = true
				if !deferred {
					g.fresh[id] = row
				}
				continue
			}
			// Parked drags use their recorded anchor in reconcile.
			if !deferred {
				dragged[id] = true
			}
		}
		if err := taskTraceDropRemovalCheckpoint(s, row.ID); err != nil {
			return nil, false, err
		}
	}
	if canWrite {
		visible := after
		if len(g.held) > 0 {
			visible = slices.DeleteFunc(slices.Clone(after), func(id string) bool { return g.held[id] })
		}
		shared = taskTraceApplyOrderChanges(shared, before, visible, dragged)
	}
	if len(g.fresh)+len(g.parked) > 0 {
		if err := g.reconcile(s, manifest, node, actor, items, shared, before, after); err != nil {
			return nil, false, err
		}
	}
	return shared, len(g.held) > 0, nil
}

func (g *taskTraceOrderGrants) reconcile(s *xorm.Session, manifest *TaskTraceTeamManifest, node, actor string, items map[string]string, shared, before, after []string) error {
	// The order still includes slots for removed rows and unresolved
	// local versions. Only surviving shared rows can anchor a delayed drag.
	readable := make(map[string]bool, len(items))
	available := make(map[string]bool, len(items))
	for id := range items {
		readable[id] = taskTraceTeamCan(manifest, node, id, actor, false)
		available[id] = !g.held[id] && readable[id]
	}
	var fallback map[string]string
	rebase := func(row TaskTraceTeamSyncCheckpoint) TaskTraceTeamSyncCheckpoint {
		if !available[g.keys[row.Generation[17:]]] {
			if fallback == nil {
				fallback = taskTraceOrderNeighbors(before, available)
			}
			if target := fallback[row.Generation[16:]]; target != "" {
				row.Generation = row.Generation[:16] + target
			}
		}
		return row
	}
	previous := make([]string, len(g.parked))
	for i, row := range g.parked {
		previous[i] = row.Generation
		delete(available, g.item(row))
	}
	for i, row := range g.parked {
		g.parked[i] = rebase(row)
	}
	g.split()
	if len(g.fresh) > 0 {
		taskTraceOrderBlocks(g.fresh, after)
		for id, row := range g.fresh {
			row.Generation = strings.ToLower(row.Generation)
			g.fresh[id] = rebase(row)
		}
	}
	var resumed []TaskTraceTeamSyncCheckpoint
	for i, row := range g.parked {
		id := g.item(row)
		if !g.held[id] {
			resumed = append(resumed, row)
		} else if previous[i] != row.Generation {
			g.fresh[id] = row
		}
	}
	for _, row := range g.fresh {
		if _, err := s.ID(row.ID).Cols("generation").Update(&row); err != nil {
			return err
		}
	}
	if len(resumed) > 0 {
		taskTraceResumeVisibleOrders(shared, resumed, g.keys, readable)
	}
	return nil
}

// A late grant may arrive after the list has changed. As for a live drag,
// leave every slot the member cannot see untouched, including hidden rows
// between the dragged row and its destination.
func taskTraceResumeVisibleOrders(shared []string, resumed []TaskTraceTeamSyncCheckpoint, keys map[string]string, readable map[string]bool) {
	var visible []string
	var slots []int
	for i, id := range shared {
		if readable[id] {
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

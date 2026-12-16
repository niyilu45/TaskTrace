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
	"reflect"
	"strconv"

	"xorm.io/xorm"
)

// The list edits, removal receipt and move intent commit together. Keep only
// local task IDs and a digest, never a second copy of the user's content.
func taskTraceMovePrefix(share string) string {
	return "move:" + taskTraceTeamVersion(share)[:20] + ":"
}

func taskTraceMoveKey(share, id string) string {
	return taskTraceMovePrefix(share) + taskTraceTeamVersion(id)[:36]
}

func taskTraceMoveEnds(row TaskTraceTeamSyncCheckpoint) (int64, int64, error) {
	if len(row.Generation) == 32 {
		from, err := strconv.ParseInt(row.Generation[:16], 16, 64)
		to, err2 := strconv.ParseInt(row.Generation[16:], 16, 64)
		if err == nil && err2 == nil && from > 0 && to > 0 {
			return from, to, nil
		}
	}
	return 0, 0, fmt.Errorf("invalid pending item move %s", row.ID)
}

// The final list alone cannot identify intermediate tasks: both the add
// and remove comments (including note and image snapshots) survive there.
// Remember each distinct stop, even for round trips, until it is protected.
func taskTraceMoveViaPrefix(key string) string {
	return "via:" + taskTraceTeamVersion(key)[:40] + ":"
}

func taskTraceDropMove(s *xorm.Session, key string) error {
	if _, err := s.Where("id LIKE ? OR id LIKE ?", taskTraceMoveViaPrefix(key)+"%", taskTraceMoveImagePrefix(key)+"%").Delete(&TaskTraceTeamSyncCheckpoint{}); err != nil {
		return err
	}
	return taskTraceDropRemovalCheckpoint(s, key)
}

func (m *TaskTraceOutstandingMove) queueSharedMove(s *xorm.Session) error {
	return m.queueTransfer(s, false)
}

func (m *TaskTraceOutstandingMove) queueReverseMove(s *xorm.Session) error {
	return m.queueTransfer(s, true)
}

// Count repeated visits so undoing the last visit does not expose a
// previous visit to the same node (A -> B -> C -> B -> undo).
func taskTraceAdjustMoveStop(s *xorm.Session, key string, task int64, undo bool) error {
	id := taskTraceMoveViaPrefix(key) + strconv.FormatInt(task, 10)
	var row TaskTraceTeamSyncCheckpoint
	found, err := s.ID(id).Get(&row)
	if err != nil {
		return err
	}
	count := 0
	if found {
		count, err = strconv.Atoi(row.Generation)
		if err != nil || count < 1 {
			return fmt.Errorf("invalid pending item stop %s", id)
		}
		if err := taskTraceDropRemovalCheckpoint(s, id); err != nil {
			return err
		}
	}
	if undo {
		count--
	} else {
		count++
	}
	if count < 1 {
		return nil
	}
	_, err = s.Insert(&TaskTraceTeamSyncCheckpoint{ID: id, Generation: strconv.Itoa(count)})
	return err
}

func (m *TaskTraceOutstandingMove) queueTransfer(s *xorm.Session, undo bool) error {
	for share := range m.shares {
		key := taskTraceMoveKey(share, m.ItemID)
		var row TaskTraceTeamSyncCheckpoint
		ok, err := s.ID(key).Get(&row)
		if err != nil {
			return err
		}
		from := m.TaskID
		if ok {
			first, last, err := taskTraceMoveEnds(row)
			if err != nil {
				return err
			}
			if last == from {
				from = first
				stop := last
				if undo {
					stop = m.TargetTaskID
				}
				if stop != first {
					if err := taskTraceAdjustMoveStop(s, key, stop, undo); err != nil {
						return err
					}
				}
			}
			if err := taskTraceDropRemovalCheckpoint(s, key); err != nil {
				return err
			}
		}
		if from == m.TargetTaskID && undo {
			// An unpublished drag and its undo have no surviving activity.
			stops, err := s.Where("id LIKE ?", taskTraceMoveViaPrefix(key)+"%").Exist(&TaskTraceTeamSyncCheckpoint{})
			if err != nil {
				return err
			}
			if !stops {
				if err := taskTraceDropMove(s, key); err != nil {
					return err
				}
				continue
			}
		}
		if err := m.queueImageCopies(s, key); err != nil {
			return err
		}
		row = TaskTraceTeamSyncCheckpoint{ID: key, Generation: fmt.Sprintf("%016x%016x", from, m.TargetTaskID)}
		if _, err := s.Insert(&row); err != nil {
			return err
		}
	}
	return nil
}

type taskTraceItemTransfer struct {
	key, from, to, id string
	via               []string
	deleted           bool
	copies            map[string]string
}

func (m *taskTraceItemTransfer) hold(pending map[string]bool) {
	pending[m.from], pending[m.to] = true, true
	for _, node := range m.via {
		pending[node] = true
	}
}

func (m *taskTraceItemTransfer) destinations() []string {
	if m.from == m.to {
		return m.via
	}
	return append([]string{m.to}, m.via...)
}

func (m *taskTraceItemTransfer) loadStops(s *xorm.Session, binding *TaskTraceTeamBinding) error {
	var rows []TaskTraceTeamSyncCheckpoint
	prefix := taskTraceMoveViaPrefix(m.key)
	if err := s.Where("id LIKE ?", prefix+"%").Find(&rows); err != nil {
		return err
	}
	for _, row := range rows {
		id, err := strconv.ParseInt(row.ID[len(prefix):], 10, 64)
		if err != nil || id <= 0 {
			return fmt.Errorf("invalid pending item stop %s", row.ID)
		}
		node := taskTraceTeamNodeForTask(binding, id)
		if node != m.from && node != m.to {
			m.via = append(m.via, node)
		}
	}
	return nil
}

// The destination inherits its task's permissions, capped by those of the
// original item. Never publish when an immutable role would break that cap.
func (m *taskTraceItemTransfer) permissions(manifest *TaskTraceTeamManifest, destination string) ([]TaskTraceTeamMemberPermission, bool) {
	key := taskTraceTeamPermissionKey(destination, m.id)
	inherited := manifest.Permissions[key]
	if len(inherited) == 0 {
		// An intermediate (or already removed) item isn't part of the
		// active list when the regular permission pass runs.
		inherited = manifest.Permissions[destination]
	}
	rules := append([]TaskTraceTeamMemberPermission(nil), inherited...)
	sources := []string{m.from}
	if prior, ok := manifest.ItemRoutes[taskTraceTeamPermissionKey(m.from, m.id)]; ok && prior.To != m.to {
		sources = append(sources, prior.To)
	}
	for i := range rules {
		rule := &rules[i]
		for _, source := range sources {
			if !taskTraceTeamCan(manifest, source, "", rule.Username, false) || !taskTraceTeamCan(manifest, source, m.id, rule.Username, false) {
				rule.Read, rule.Write = false, false
			} else if !taskTraceTeamCan(manifest, source, m.id, rule.Username, true) {
				rule.Write = false
			}
		}
		if (rule.Owner || rule.Assignee) && !rule.Write {
			return nil, false
		}
	}
	return rules, len(rules) > 0
}

func (m *taskTraceItemTransfer) identify(share string, tasks map[string]TaskTraceTeamTask, base map[string]TaskTraceTeamBase) {
	target, visible := tasks[m.to]
	if !visible {
		return
	}
	match := func(body string) string {
		items, _ := taskTraceTeamOutstandingItems(body)
		for id := range items {
			if taskTraceMoveKey(share, id) == m.key {
				return id
			}
		}
		return ""
	}
	m.id = match(target.Outstanding)
	if m.id != "" {
		return
	}
	// Deleting before publication leaves the activity and images. Restrict
	// that history too, but do not route the deleted item to the destination.
	m.deleted = true
	m.id = match(base[m.from].Outstanding)
	if m.id != "" {
		return
	}
	for _, node := range m.destinations() {
		for _, event := range tasks[node].Comments {
			if id := taskTraceActivityItem(event.Body); id != "" && taskTraceMoveKey(share, id) == m.key {
				m.id = id
				return
			}
		}
	}
}

// Pair both halves while holding the share lock. If a grant was withdrawn
// since the drag, neither the removal nor the insertion may reach a peer.
func taskTracePlanItemMoves(s *xorm.Session, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, local TaskTraceTeamSnapshot, pending map[string]bool) ([]taskTraceItemTransfer, error) {
	var rows []TaskTraceTeamSyncCheckpoint
	if err := s.Where("id LIKE ?", taskTraceMovePrefix(binding.ShareID)+"%").Find(&rows); err != nil || len(rows) == 0 {
		return nil, err
	}
	tasks := taskTraceTeamTaskMap(local)
	var moves []taskTraceItemTransfer
	for _, row := range rows {
		source, target, err := taskTraceMoveEnds(row)
		if err != nil {
			return nil, err
		}
		m := taskTraceItemTransfer{key: row.ID, from: taskTraceTeamNodeForTask(binding, source), to: taskTraceTeamNodeForTask(binding, target)}
		if err := m.loadStops(s, binding); err != nil {
			return nil, err
		}
		m.identify(binding.ShareID, tasks, local.Base)
		if m.deleted && m.id == "" {
			if err := taskTraceDropMove(s, row.ID); err != nil {
				return nil, err
			}
			continue
		}
		if err := m.loadImageCopies(s, tasks); err != nil {
			return nil, err
		}
		moves = append(moves, m)
		_, sourceVisible := tasks[m.from]
		if prior, ok := manifest.ItemRoutes[taskTraceTeamPermissionKey(m.from, m.id)]; ok && prior.To != m.to {
			if pending[prior.To] || !taskTraceTeamCan(manifest, prior.To, "", local.Actor, true) || !taskTraceTeamCan(manifest, prior.To, m.id, local.Actor, true) {
				m.hold(pending)
			}
		}
		if !sourceVisible || m.id == "" || !taskTraceTeamCan(manifest, m.from, "", local.Actor, true) || !taskTraceTeamCan(manifest, m.from, m.id, local.Actor, true) {
			m.hold(pending)
		}
		for _, node := range m.destinations() {
			_, visible := tasks[node]
			_, allowed := m.permissions(manifest, node)
			if !visible || !allowed || !taskTraceTeamCan(manifest, node, "", local.Actor, true) || !taskTraceTeamCan(manifest, node, m.id, local.Actor, true) {
				m.hold(pending)
			}
		}
	}
	// Several transfers may share one list. Keep every linked pair together.
	for changed := true; changed; {
		changed = false
		for _, m := range moves {
			for _, node := range m.destinations() {
				if pending[m.from] != pending[node] {
					m.hold(pending)
					changed = true
					break
				}
			}
		}
	}
	return moves, nil
}

func taskTraceApplyMoveRules(manifest *TaskTraceTeamManifest, moves []taskTraceItemTransfer, pending map[string]bool) bool {
	changed := false
	for _, m := range moves {
		if pending[m.from] || pending[m.to] {
			continue
		}
		if m.rememberImageCopies(manifest) {
			changed = true
		}
		for _, node := range m.destinations() {
			key := taskTraceTeamPermissionKey(node, m.id)
			if rules, ok := m.permissions(manifest, node); ok && !reflect.DeepEqual(rules, manifest.Permissions[key]) {
				manifest.Permissions[key] = rules
				changed = true
			}
		}
	}
	return changed
}

func taskTraceFinishItemMoves(s *xorm.Session, moves []taskTraceItemTransfer, excluded map[string]bool) error {
	for _, m := range moves {
		if !excluded[m.from] && !excluded[m.to] {
			if err := taskTraceDropMove(s, m.key); err != nil {
				return err
			}
		}
	}
	return nil
}

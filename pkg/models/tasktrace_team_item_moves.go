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

func (m *TaskTraceOutstandingMove) queueSharedMove(s *xorm.Session) error {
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
			}
			if err := taskTraceDropRemovalCheckpoint(s, key); err != nil {
				return err
			}
		}
		if from != m.TargetTaskID {
			row = TaskTraceTeamSyncCheckpoint{ID: key, Generation: fmt.Sprintf("%016x%016x", from, m.TargetTaskID)}
			if _, err := s.Insert(&row); err != nil {
				return err
			}
		}
	}
	return nil
}

type taskTraceItemTransfer struct {
	key, from, to, id string
}

// The destination inherits its task's permissions, capped by those of the
// original item. Never publish when an immutable role would break that cap.
func (m taskTraceItemTransfer) permissions(manifest *TaskTraceTeamManifest) ([]TaskTraceTeamMemberPermission, bool) {
	key := taskTraceTeamPermissionKey(m.to, m.id)
	rules := append([]TaskTraceTeamMemberPermission(nil), manifest.Permissions[key]...)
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
		items, _ := taskTraceTeamOutstandingItems(tasks[m.to].Outstanding)
		for id := range items {
			if taskTraceMoveKey(binding.ShareID, id) == row.ID {
				m.id = id
				break
			}
		}
		if m.id == "" {
			// Undone or deleted before publication. A suspended target is
			// different: wait for the whole branch to become available.
			if _, ok := tasks[m.to]; ok {
				if err := taskTraceDropRemovalCheckpoint(s, row.ID); err != nil {
					return nil, err
				}
				continue
			}
		}
		moves = append(moves, m)
		_, sourceVisible := tasks[m.from]
		if prior, ok := manifest.ItemRoutes[taskTraceTeamPermissionKey(m.from, m.id)]; ok && prior.To != m.to {
			if pending[prior.To] || !taskTraceTeamCan(manifest, prior.To, "", local.Actor, true) || !taskTraceTeamCan(manifest, prior.To, m.id, local.Actor, true) {
				pending[m.from], pending[m.to] = true, true
			}
		}
		_, allowed := m.permissions(manifest)
		if !sourceVisible || !allowed || m.id == "" ||
			!taskTraceTeamCan(manifest, m.from, "", local.Actor, true) || !taskTraceTeamCan(manifest, m.from, m.id, local.Actor, true) ||
			!taskTraceTeamCan(manifest, m.to, "", local.Actor, true) || !taskTraceTeamCan(manifest, m.to, m.id, local.Actor, true) {
			pending[m.from], pending[m.to] = true, true
		}
	}
	// Several transfers may share one list. Keep every linked pair together.
	for changed := true; changed; {
		changed = false
		for _, m := range moves {
			if pending[m.from] != pending[m.to] {
				pending[m.from], pending[m.to] = true, true
				changed = true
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
		key := taskTraceTeamPermissionKey(m.to, m.id)
		if rules, ok := m.permissions(manifest); ok && !reflect.DeepEqual(rules, manifest.Permissions[key]) {
			manifest.Permissions[key] = rules
			changed = true
		}
	}
	return changed
}

func taskTraceFinishItemMoves(s *xorm.Session, moves []taskTraceItemTransfer, excluded map[string]bool) error {
	for _, m := range moves {
		if !excluded[m.from] && !excluded[m.to] {
			if err := taskTraceDropRemovalCheckpoint(s, m.key); err != nil {
				return err
			}
		}
	}
	return nil
}

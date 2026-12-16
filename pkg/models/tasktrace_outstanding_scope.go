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
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"

	"code.vikunja.io/api/pkg/web"
	"xorm.io/xorm"
)

type errTaskTraceItemMoveConfirmation struct{ intoTeam bool }

func (e errTaskTraceItemMoveConfirmation) Error() string {
	return "moving this outstanding item changes who can see it"
}

//nolint:gosmopolitan // Displayed in the desktop drag confirmation.
func (e errTaskTraceItemMoveConfirmation) HTTPError() web.HTTPError {
	message := "移至个人任务后，所有协作成员的原任务中都会移除这条遗留事项。"
	if e.intoTeam {
		message = "移至共享任务后，有权查看目标任务的成员将能看到这条遗留事项、备注和图片。"
	}
	return web.HTTPError{HTTPCode: http.StatusConflict, Code: 4101, Message: message}
}

// Store only a digest in undo history. Include both sides in move order:
// a private-to-shared move must not authorize a later move the other way
// around, even if the same share still exists. Ignore unrelated shares,
// sync metadata, and changes to the ordering or spelling of member names.
func (state *taskTraceTeamState) itemMoveScope(from, to map[string]bool) (string, error) {
	var scopes []string
	for i := range state.Bindings {
		b := &state.Bindings[i]
		if !from[b.ShareID] && !to[b.ShareID] {
			continue
		}
		members := make(map[string]bool, len(b.Members))
		for _, name := range b.Members {
			if key := taskTraceTeamMembershipName(name); key != "" {
				members[strings.ToLower(key)] = true
			}
		}
		// JSON sorts map keys and escapes separators within account names.
		entry, err := json.Marshal(struct {
			Share, Repository, Owner, Token string
			Source, Target                  bool
			Members                         map[string]bool
		}{
			Share:      b.ShareID,
			Repository: taskTraceTeamAccessCacheKey(b.Repository),
			Owner:      strings.ToLower(taskTraceTeamMembershipName(b.Owner)),
			Token:      taskTraceTeamTokenHash(b.Secret),
			Source:     from[b.ShareID],
			Target:     to[b.ShareID],
			Members:    members,
		})
		if err != nil {
			return "", err
		}
		scopes = append(scopes, string(entry))
	}
	slices.Sort(scopes)
	return taskTraceTeamVersion(strings.Join(scopes, "\n")), nil
}

// A drag is a transfer of the actual item, not a change to the user's local
// task tree. A move between two independent repositories cannot commit both
// sides together. Do not turn it into an implicit copy followed by deletion.
//
//nolint:gosmopolitan // Displayed in the desktop drag error.
func (m *TaskTraceOutstandingMove) checkMoveScopes(s *xorm.Session) (bool, error) {
	m.shares = nil
	m.moveScope = ""
	if m.TaskID == m.TargetTaskID {
		return true, nil
	}
	var state taskTraceTeamState
	var err error
	if taskTraceTeamEnabled() {
		state, err = taskTraceTeamLoadState()
		if err != nil {
			return false, err
		}
	}
	var from, to map[string]bool
	if len(state.Bindings) != 0 {
		from, err = state.moveScopes(s, m.TaskID)
		if err != nil {
			return false, err
		}
		to, err = state.moveScopes(s, m.TargetTaskID)
		if err != nil {
			return false, err
		}
	}
	if m.undoScope == nil {
		m.moveScope, err = state.itemMoveScope(from, to)
		if err != nil {
			return false, err
		}
	} else {
		// Compare in the original direction before accepting even an equal
		// pair of scopes. Both tasks may have been newly shared together.
		// Legacy entries can only transfer between two private tasks.
		legacyPrivate := *m.undoScope == "" && len(from) == 0 && len(to) == 0
		expected, err := state.itemMoveScope(to, from)
		if err != nil {
			return false, err
		}
		if !legacyPrivate && *m.undoScope != expected {
			return false, ErrTaskTraceUndoConflict{"无法确认两个任务的共享范围与移动时一致，已取消撤销。请检查共享成员后手动移动遗留事项。"}
		}
	}
	if maps.Equal(from, to) {
		m.shares = from
		return true, nil
	}
	if len(from) > 0 && len(to) > 0 {
		return false, ErrTaskTraceOutstandingMove{"两个任务的共享范围不同，无法直接移动遗留事项。原条目已保留。"}
	}
	if !m.ConfirmShare && m.undoScope == nil {
		return false, errTaskTraceItemMoveConfirmation{intoTeam: len(to) > 0}
	}
	return true, nil
}

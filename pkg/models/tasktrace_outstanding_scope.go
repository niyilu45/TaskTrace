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
	"maps"
	"net/http"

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

// A drag is a transfer of the actual item, not a change to the user's local
// task tree. A move between two independent repositories cannot commit both
// sides together. Do not turn it into an implicit copy followed by deletion.
//
//nolint:gosmopolitan // Displayed in the desktop drag error.
func (m *TaskTraceOutstandingMove) checkMoveScopes(s *xorm.Session) (bool, error) {
	m.shares = nil
	if m.TaskID == m.TargetTaskID || !taskTraceTeamEnabled() {
		return true, nil
	}
	state, err := taskTraceTeamLoadState()
	if err != nil || len(state.Bindings) == 0 {
		return err == nil, err
	}
	from, err := state.moveScopes(s, m.TaskID)
	if err != nil {
		return false, err
	}
	to, err := state.moveScopes(s, m.TargetTaskID)
	if err != nil {
		return false, err
	}
	if maps.Equal(from, to) {
		m.shares = from
		return true, nil
	}
	if len(from) > 0 && len(to) > 0 {
		return false, ErrTaskTraceOutstandingMove{"两个任务的共享范围不同，无法直接移动遗留事项。原条目已保留。"}
	}
	if !m.ConfirmShare {
		return false, errTaskTraceItemMoveConfirmation{intoTeam: len(to) > 0}
	}
	return true, nil
}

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
	"net/http"

	"code.vikunja.io/api/pkg/web"
	"xorm.io/xorm"
)

// ErrTaskTraceMoveShareConfirmation is returned before changing a parent,
// position or project. Only an explicit retry may publish a personal subtree.
type ErrTaskTraceMoveShareConfirmation struct{}

func (ErrTaskTraceMoveShareConfirmation) Error() string {
	return "moving this personal task would share its entire subtree"
}

//nolint:gosmopolitan // The desktop and web clients display these messages directly.
func (ErrTaskTraceMoveShareConfirmation) HTTPError() web.HTTPError {
	return web.HTTPError{HTTPCode: http.StatusConflict, Code: 4100, Message: "移动后，目标协作成员将能查看这项任务和子任务的进展、评论、遗留事项及附件。请在概览中确认后再移动。"}
}

// Resolve every enclosing share, including overlapping links and a new
// parent's unsynchronized ancestors. A received task placed under a private
// parent keeps its original sharing scope, just like the snapshot walker.
func (state *taskTraceTeamState) moveScopes(s *xorm.Session, id int64) (map[string]bool, error) {
	scopes := make(map[string]bool)
	seen := map[int64]bool{}
	pending := []int64{id}
	for depth := 0; len(pending) > 0; depth++ {
		if depth >= MaxTaskHierarchyDepth {
			return nil, ErrTaskHierarchyDepth{}
		}
		level := pending
		pending = nil
		for _, taskID := range level {
			if seen[taskID] {
				continue
			}
			seen[taskID] = true
			for i := range state.Bindings {
				b := &state.Bindings[i]
				if b.RootTaskID == taskID || taskTraceTeamNodeForTask(b, taskID) != "" {
					scopes[b.ShareID] = true
				}
			}
			task, err := GetTaskByIDSimple(s, taskID)
			if err != nil {
				return nil, err
			}
			if task.TaskTraceSharedParentID != nil {
				continue
			}
			var parents []TaskRelation
			if err := s.Where("task_id = ? AND relation_kind = ?", taskID, RelationKindParenttask).Find(&parents); err != nil {
				return nil, err
			}
			for _, p := range parents {
				pending = append(pending, p.OtherTaskID)
			}
		}
	}
	return scopes, nil
}

// Both drag-and-drop and the public relation endpoint can join existing
// trees. Creating a brand new child in its parent's transaction has no
// existing personal history to disclose and uses its usual permission path.
//
//nolint:gosmopolitan // Local collaboration prompt.
func taskTraceCheckShareMove(s *xorm.Session, child, parent int64, confirmed bool) error {
	if parent == 0 || child == parent || !taskTraceTeamEnabled() {
		return nil
	}
	state, err := taskTraceTeamLoadState()
	if err != nil || len(state.Bindings) == 0 {
		return err
	}
	target, err := state.moveScopes(s, parent)
	if err != nil || len(target) == 0 {
		return err
	}
	source, err := state.moveScopes(s, child)
	if err != nil {
		return err
	}
	for share := range target {
		if source[share] {
			continue
		}
		if len(source) > 0 {
			return ErrTaskTraceMoveInvalid{"不能将已有协作任务移入其他共享范围。可以移到个人任务下或项目根目录。"}
		}
		ids, _, err := taskTraceTeamSubtree(s, child)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if taskTraceTeamMappedBinding(&state, id) != nil {
				return ErrTaskTraceMoveInvalid{"子任务中已有独立共享的任务，请先将它移出，再移动父任务。"}
			}
		}
		if !confirmed {
			return ErrTaskTraceMoveShareConfirmation{}
		}
		break
	}
	return nil
}

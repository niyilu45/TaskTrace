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

import "xorm.io/xorm"

// A recipient can promote a task to a local root without moving it on the
// owner's tree. Walk the parent links used for publication independently of
// the local depth check. A freshly created descendant may not yet have a
// shared node ID; its local links still lead to the moved ancestor.
func taskTraceCheckSharedSubtaskDepth(s *xorm.Session, parent Task, localDepth int) error {
	if !taskTraceTeamEnabled() || (localDepth == 1 && parent.TaskTraceSharedParentID == nil) {
		return nil
	}

	pending := []int64{parent.ID}
	for level := 1; level < MaxTaskHierarchyDepth; level++ {
		var parents []taskTraceTeamPermissionParentRow
		if err := taskTraceTeamPermissionParents(s).In("t.id", pending).Find(&parents); err != nil {
			return err
		}
		pending = pending[:0]
		for _, row := range parents {
			id := row.LocalParentID
			if row.SharedParentID != nil {
				// An explicit zero means a shared root under a personal parent.
				id = *row.SharedParentID
			}
			if id != 0 {
				pending = append(pending, id)
			}
		}
		if len(pending) == 0 {
			return nil
		}
	}

	// Ignore stale placement metadata if the share was removed. Only the
	// over-depth path needs another read of the local binding file.
	state, err := taskTraceTeamLoadState()
	if err != nil {
		return err
	}
	binding, err := taskTraceTeamLocalBinding(s, &state, parent.ID)
	if err != nil || binding == nil {
		return err
	}
	return ErrTaskHierarchyDepth{}
}

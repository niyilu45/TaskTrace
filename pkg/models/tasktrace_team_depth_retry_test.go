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
	"testing"

	"github.com/stretchr/testify/require"
	"xorm.io/xorm"
)

func TestTaskTraceTeamDeepLocalPlacementDoesNotBlockOtherChanges(t *testing.T) {
	peers := taskTraceLifecyclePeers(t)
	owner, member := peers[0], peers[1]
	member.edit(t, func(s *xorm.Session) {
		var parent int64
		for level := 1; level <= 4; level++ {
			personal := &Task{Title: fmt.Sprintf("Local %d", level), ProjectID: member.binding.ProjectID, ParentTaskID: parent}
			require.NoError(t, personal.Create(s, member.actor))
			parent = personal.ID
		}
		taskTraceMoveForDepthTest(t, s, member, member.binding.NodeTasks["child"], parent)
	})
	var nested, leaf, sibling int64
	owner.edit(t, func(s *xorm.Session) {
		create := func(title string, parent int64) int64 {
			child := &Task{Title: title, ProjectID: owner.binding.ProjectID, ParentTaskID: parent}
			require.NoError(t, child.Create(s, owner.actor))
			return child.ID
		}
		nested = create("Deferred", owner.binding.NodeTasks["child"])
		leaf = create("Later", nested)
		sibling = create("Sibling", owner.binding.RootTaskID)
		owner.list(t, s, "root", func(items map[string]string) { items["ok"] = "New item" })
	})
	owner.sync(t)
	nestedNode := taskTraceTeamNodeForTask(&owner.binding, nested)
	leafNode := taskTraceTeamNodeForTask(&owner.binding, leaf)
	siblingNode := taskTraceTeamNodeForTask(&owner.binding, sibling)
	for range 2 {
		member.edit(t, func(s *xorm.Session) {
			_, err := TaskTraceTeamSync(s, member.actor)
			require.NoError(t, err)
			state, err := taskTraceTeamLoadState()
			require.NoError(t, err)
			member.binding = state.Bindings[0]
			require.Contains(t, member.binding.LastError, "2 ")
			require.NotContains(t, member.binding.NodeTasks, nestedNode)
			require.NotContains(t, member.binding.NodeTasks, leafNode)
			require.NotZero(t, member.binding.NodeTasks[siblingNode])
			list, err := taskTraceReadOutstanding(s, member.binding.RootTaskID)
			require.NoError(t, err)
			require.Contains(t, list.original, "New item")
		})
		owner.sync(t)
	}
	member.edit(t, func(s *xorm.Session) {
		taskTraceMoveForDepthTest(t, s, member, member.binding.NodeTasks["child"], 0)
	})
	member.sync(t)
	member.sync(t)
	member.edit(t, func(s *xorm.Session) {
		nestedID := member.binding.NodeTasks[nestedNode]
		require.NotZero(t, nestedID)
		require.Equal(t, []int64{member.binding.NodeTasks["child"]}, taskTraceParentIDs(t, s, nestedID))
		require.Equal(t, []int64{nestedID}, taskTraceParentIDs(t, s, member.binding.NodeTasks[leafNode]))
		count, err := s.Where("project_id = ? AND title IN (?, ?)", member.binding.ProjectID, "Deferred", "Later").Count(&Task{})
		require.NoError(t, err)
		require.EqualValues(t, 2, count)
	})
}

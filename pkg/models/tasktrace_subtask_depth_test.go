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

func taskTraceMoveForDepthTest(t *testing.T, s *xorm.Session, member *taskTraceSyncPeer, id, parent int64) {
	t.Helper()
	views, err := getViewsForProject(s, member.binding.ProjectID)
	require.NoError(t, err)
	require.NotEmpty(t, views)
	move := &TaskTraceMove{TaskID: id, ProjectViewID: views[0].ID, ParentID: parent}
	allowed, err := move.CanCreate(s, member.actor)
	require.NoError(t, err)
	require.True(t, allowed)
	require.NoError(t, move.Create(s, member.actor))
}

func taskTraceRejectSixthLevel(t *testing.T, s *xorm.Session, member *taskTraceSyncPeer, parentID int64) {
	t.Helper()
	child := &Task{Title: "Invalid sixth level", ProjectID: member.binding.ProjectID, ParentTaskID: parentID}
	allowed, err := child.CanCreate(s, member.actor)
	require.ErrorAs(t, err, &ErrTaskHierarchyDepth{})
	require.False(t, allowed)
	require.ErrorAs(t, child.Create(s, member.actor), &ErrTaskHierarchyDepth{})
	count, err := s.Where("project_id = ? AND title = ?", child.ProjectID, child.Title).Count(&Task{})
	require.NoError(t, err)
	require.Zero(t, count, "depth rejection must not leave an orphan")
}

func TestTaskTraceSharedSubtaskDepthAfterLocalPromotion(t *testing.T) {
	peers := taskTraceLifecyclePeers(t)
	owner, member := peers[0], peers[1]
	var fourth, fifth int64
	owner.edit(t, func(s *xorm.Session) {
		parent := owner.binding.NodeTasks["child"]
		for level := 3; level <= 5; level++ {
			child := &Task{Title: fmt.Sprintf("Level %d", level), ProjectID: owner.binding.ProjectID, ParentTaskID: parent}
			require.NoError(t, child.Create(s, owner.actor))
			fourth, fifth = parent, child.ID
			parent = child.ID
		}
	})
	owner.sync(t)
	member.sync(t)
	localFourth := member.binding.NodeTasks[taskTraceTeamNodeForTask(&owner.binding, fourth)]
	localFifth := member.binding.NodeTasks[taskTraceTeamNodeForTask(&owner.binding, fifth)]
	require.NotZero(t, localFourth)
	require.NotZero(t, localFifth)

	var newFifth int64
	member.edit(t, func(s *xorm.Session) {
		// Promoting level five changes only the member's view. A child here
		// used to be published successfully but broke the owner's next sync.
		taskTraceMoveForDepthTest(t, s, member, localFifth, 0)
		require.Empty(t, taskTraceParentIDs(t, s, localFifth))
		taskTraceRejectSixthLevel(t, s, member, localFifth)

		// A promoted fourth level still has room for one child. Its new
		// child has no node mapping until the member's next sync.
		taskTraceMoveForDepthTest(t, s, member, localFourth, 0)
		child := &Task{Title: "Another level five", ProjectID: member.binding.ProjectID, ParentTaskID: localFourth}
		require.NoError(t, child.Create(s, member.actor))
		newFifth = child.ID
		taskTraceRejectSixthLevel(t, s, member, newFifth)
	})
	member.sync(t)
	owner.sync(t)
	imported := owner.binding.NodeTasks[taskTraceTeamNodeForTask(&member.binding, newFifth)]
	require.NotZero(t, imported)
	owner.edit(t, func(s *xorm.Session) {
		for _, child := range []int64{fifth, imported} {
			require.Equal(t, []int64{fourth}, taskTraceParentIDs(t, s, child))
		}
	})
}

func TestTaskTraceSharedSubtaskStillRespectsLocalDepth(t *testing.T) {
	member := taskTraceLifecyclePeers(t)[1]
	member.edit(t, func(s *xorm.Session) {
		var parent int64
		for level := 1; level <= 4; level++ {
			task := &Task{Title: fmt.Sprintf("Personal level %d", level), ProjectID: member.binding.ProjectID, ParentTaskID: parent}
			require.NoError(t, task.Create(s, member.actor))
			parent = task.ID
		}
		child := member.binding.NodeTasks["child"]
		taskTraceMoveForDepthTest(t, s, member, child, parent)
		require.Equal(t, []int64{parent}, taskTraceParentIDs(t, s, child))
		taskTraceRejectSixthLevel(t, s, member, child)
	})
}

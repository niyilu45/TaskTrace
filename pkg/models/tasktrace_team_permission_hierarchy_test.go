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
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"xorm.io/xorm"
)

func TestTaskTraceIncomingBranch(t *testing.T) {
	manifest := &TaskTraceTeamManifest{
		Owner: "alice", RootNode: "root", Members: []string{"alice", "bob"},
		Permissions: map[string][]TaskTraceTeamMemberPermission{},
	}
	parents := map[string]string{"leaf": "new", "new": "root", "root": ""}
	states := map[string]TaskTraceTeamTaskState{"old": {Deleted: true}}
	visible := func() bool { return taskTraceIncomingBranch("leaf", parents, states, manifest, "bob") }

	require.True(t, visible())
	manifest.Permissions["new"] = []TaskTraceTeamMemberPermission{{Username: "bob"}}
	require.False(t, visible())
	manifest.Permissions["new"][0].Read = true
	require.True(t, visible())
	parents["new"] = "missing"
	require.False(t, visible())
	parents["new"] = "old"
	parents["old"] = "root"
	require.False(t, visible())
	parents["new"] = "leaf"
	require.False(t, visible())
	parents["new"] = "p1"
	parents["p1"], parents["p2"] = "p2", "root"
	require.True(t, visible())
	parents["p2"], parents["p3"] = "p3", "root"
	require.False(t, visible())
}

func TestTaskTraceTeamMovedSubtaskPermissionInheritance(t *testing.T) {
	peers := taskTraceLifecyclePeers(t)
	member := peers[1]
	parent := member.binding.NodeTasks["child"]
	var descendant int64
	member.edit(t, func(s *xorm.Session) {
		task := &Task{Title: "Shared descendant", ParentTaskID: parent, ProjectID: member.binding.ProjectID}
		require.NoError(t, task.Create(s, member.actor))
		descendant = task.ID
	})
	member.sync(t)
	node := taskTraceTeamNodeForTask(&member.binding, descendant)
	require.NotEmpty(t, node)
	member.edit(t, func(s *xorm.Session) {
		member.list(t, s, node, func(items map[string]string) { items["entry"] = "Follow up" })
	})
	member.sync(t)
	member.edit(t, func(s *xorm.Session) {
		project := &Project{Title: "My separate project"}
		require.NoError(t, project.Create(s, member.actor))
		require.NotEmpty(t, project.Views)
		move := &TaskTraceMove{TaskID: descendant, ProjectID: project.ID, ProjectViewID: project.Views[0].ID}
		allowed, err := move.CanCreate(s, member.actor)
		require.NoError(t, err)
		require.True(t, allowed)
		require.NoError(t, move.Create(s, member.actor))
		require.Empty(t, taskTraceParentIDs(t, s, descendant))
		moved, err := GetTaskByIDSimple(s, descendant)
		require.NoError(t, err)
		require.NotNil(t, moved.TaskTraceSharedParentID)
		require.Equal(t, parent, *moved.TaskTraceSharedParentID)
	})

	path := filepath.Join(taskTraceTeamShareDir(member.binding.Repository, member.binding.ShareID), "manifest.json")
	var manifest TaskTraceTeamManifest
	require.NoError(t, taskTraceTeamReadManifest(path, &manifest))
	manifest.Members = append(manifest.Members, "user3")
	manifest.Permissions["root"] = append(manifest.Permissions["root"], TaskTraceTeamMemberPermission{Username: "user3"})
	item := taskTraceTeamPermissionKey(node, "entry")
	for _, key := range []string{"child", node, item} {
		manifest.Permissions[key] = []TaskTraceTeamMemberPermission{
			{Username: "user1", Read: true, Write: true},
			{Username: "user2", Owner: true, Read: true, Write: true},
			{Username: "user3", Read: true},
		}
	}
	require.NoError(t, taskTraceTeamWriteManifest(path, &manifest))
	revoke := func(taskID int64) *TaskTraceTeamManifest {
		t.Helper()
		member.edit(t, func(s *xorm.Session) {
			_, err := TaskTraceTeamConfigurePermissions(s, member.actor, TaskTraceTeamPermissionsRequest{
				ShareID: member.binding.ShareID, TaskID: taskID, Permissions: []TaskTraceTeamPermissionUpdate{{Username: "user3"}},
			})
			require.NoError(t, err)
		})
		var current TaskTraceTeamManifest
		require.NoError(t, taskTraceTeamReadManifest(path, &current))
		return &current
	}
	current := revoke(descendant)
	require.True(t, taskTraceTeamCan(current, node, "", "user3", false), "the real parent still sets a read floor")
	require.True(t, taskTraceTeamCan(current, node, "entry", "user3", false))
	current = revoke(parent)
	for _, key := range []string{"child", node, item} {
		grants := taskTraceTeamPermissionMap(current.Permissions[key])
		require.Contains(t, grants, "user3")
		require.False(t, grants["user3"].Read, key)
		require.False(t, grants["user3"].Write, key)
		require.True(t, grants["user2"].Write, key)
		require.True(t, grants["user2"].Owner, key)
	}
}

func TestTaskTraceTeamPermissionHierarchyExplicitRoot(t *testing.T) {
	peers := taskTraceLifecyclePeers(t)
	member := peers[1]
	member.edit(t, func(s *xorm.Session) {
		ids, parents, err := taskTraceTeamPermissionHierarchy(s, &member.binding, "root")
		require.NoError(t, err)
		require.Equal(t, []string{"root", "child"}, ids)
		require.Equal(t, "root", parents["child"])

		// A stored zero identifies an independent shared root even though
		// there is a local parent relation in this project.
		zero := int64(0)
		_, err = s.ID(member.binding.NodeTasks["child"]).Cols("task_trace_shared_parent_id").Update(&Task{TaskTraceSharedParentID: &zero})
		require.NoError(t, err)
		ids, parents, err = taskTraceTeamPermissionHierarchy(s, &member.binding, "root")
		require.NoError(t, err)
		require.Equal(t, []string{"root"}, ids)
		require.NotContains(t, parents, "child")
	})
}

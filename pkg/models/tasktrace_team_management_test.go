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

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/user"
	"github.com/stretchr/testify/require"
)

func taskTraceManagementFixture(t *testing.T) (taskTraceTeamState, TaskTraceTeamManifest, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("TASKTRACE_TEAM_ROOT", root)
	t.Setenv("TASKTRACE_DATA_ROOT", t.TempDir())
	binding := TaskTraceTeamBinding{
		ShareID: "management", Repository: root, Secret: "management-secret", Owner: "user1",
		Members: []string{"user1", "user2", "user3"}, RootTaskID: 1, NodeTasks: map[string]int64{"root": 1, "child": 2},
	}
	state := taskTraceTeamState{Schema: taskTraceTeamSchema, DeviceID: "management-device", Bindings: []TaskTraceTeamBinding{binding}}
	manifest := TaskTraceTeamManifest{
		Schema: taskTraceTeamSchema, ShareID: binding.ShareID, TokenHash: taskTraceTeamTokenHash(binding.Secret),
		RootNode: "root", Owner: binding.Owner, Members: binding.Members,
		Permissions: map[string][]TaskTraceTeamMemberPermission{
			"root":  {{Username: "user1", Read: true, Write: true, Owner: true}, {Username: "user2", Read: true}, {Username: "user3"}},
			"child": {{Username: "user1", Read: true, Write: true}, {Username: "user2", Read: true, Write: true, Owner: true}, {Username: "user3", Read: true}},
		},
	}
	path := filepath.Join(taskTraceTeamShareDir(root, binding.ShareID), "manifest.json")
	require.NoError(t, taskTraceTeamSaveState(state))
	require.NoError(t, taskTraceTeamWriteJSON(path, &manifest))
	return state, manifest, path
}

func TestTaskTraceTeamManagementRejectsStaleCredentials(t *testing.T) {
	db.LoadAndAssertFixtures(t)
	actor := &user.User{ID: 2, Username: "user2"}
	for _, test := range []struct {
		name   string
		change func(*TaskTraceTeamManifest)
	}{
		{"replaced token", func(m *TaskTraceTeamManifest) { m.TokenHash = taskTraceTeamTokenHash("different") }},
		{"removed child owner", func(m *TaskTraceTeamManifest) { m.Members = []string{"user1", "user3"} }},
		{"replaced share", func(m *TaskTraceTeamManifest) { m.ShareID = "replacement" }},
		{"different owner", func(m *TaskTraceTeamManifest) { m.Owner = "user3" }},
		{"different root", func(m *TaskTraceTeamManifest) { m.RootNode = "child" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, manifest, path := taskTraceManagementFixture(t)
			binding := &state.Bindings[0]
			// Removing read access requires no Windows grant. The child owner
			// is authorized before the repository changes, not afterwards.
			request := TaskTraceTeamPermissionsRequest{TaskID: 2, ShareID: binding.ShareID, Permissions: []TaskTraceTeamPermissionUpdate{{Username: "user3"}}}
			require.NoError(t, taskTraceTeamPreparePermissionAccess(actor, request))
			test.change(&manifest)
			require.NoError(t, taskTraceTeamWriteJSON(path, &manifest))
			_, err := taskTraceTeamReadPermissionTarget(binding, actor.Username, "child", request, &TaskTraceTeamManifest{})
			require.ErrorAs(t, err, &ErrGenericForbidden{})
			s := db.NewSession()
			defer s.Close()
			_, err = TaskTraceTeamConfigurePermissions(s, actor, request)
			require.ErrorAs(t, err, &ErrGenericForbidden{})
			var after TaskTraceTeamManifest
			require.NoError(t, taskTraceTeamReadJSON(path, &after))
			require.Equal(t, manifest, after)
		})
	}
}

func TestTaskTraceTeamManagementRechecksMembershipChange(t *testing.T) {
	db.LoadAndAssertFixtures(t)
	state, manifest, path := taskTraceManagementFixture(t)
	actor := &user.User{ID: 1, Username: "user1"}
	binding := &state.Bindings[0]
	// Only retain a member who currently has no repository grant, so the
	// preflight never needs an operating system access change.
	request := TaskTraceTeamShareRequest{TaskID: binding.RootTaskID, Members: []string{"user3"}}
	manifest.Permissions["child"] = manifest.Permissions["root"]
	require.NoError(t, taskTraceTeamWriteJSON(path, &manifest))
	s := db.NewSession()
	defer s.Close()
	members, err := taskTraceTeamPrepareShareMembers(s, actor, request)
	require.NoError(t, err)
	manifest.TokenHash = taskTraceTeamTokenHash("revoked-before-write")
	require.NoError(t, taskTraceTeamWriteJSON(path, &manifest))
	_, err = taskTraceTeamUpdateMembersLocked(s, actor, state, binding, members, actor.Username)
	require.ErrorAs(t, err, &ErrGenericForbidden{})
	_, err = taskTraceTeamPrepareShareMembers(s, actor, request)
	require.ErrorAs(t, err, &ErrGenericForbidden{})
	var after TaskTraceTeamManifest
	require.NoError(t, taskTraceTeamReadJSON(path, &after))
	require.Equal(t, manifest, after)
}

func TestTaskTraceTeamManagementInitializesMissingPermissionMap(t *testing.T) {
	db.LoadAndAssertFixtures(t)
	state, manifest, path := taskTraceManagementFixture(t)
	manifest.Permissions = nil
	require.NoError(t, taskTraceTeamWriteJSON(path, &manifest))
	s := db.NewSession()
	defer s.Close()
	actor := &user.User{ID: 1, Username: "user1"}
	request := TaskTraceTeamPermissionsRequest{TaskID: 1, ShareID: state.Bindings[0].ShareID, Permissions: []TaskTraceTeamPermissionUpdate{{Username: "user2"}}}
	_, err := TaskTraceTeamConfigurePermissions(s, actor, request)
	require.NoError(t, err)
	var after TaskTraceTeamManifest
	require.NoError(t, taskTraceTeamReadJSON(path, &after))
	require.True(t, taskTraceTeamCan(&after, "root", "", "user1", true))
	require.False(t, taskTraceTeamCan(&after, "root", "", "user2", false))
	require.True(t, taskTraceTeamCan(&after, "root", "", "user3", false))
	require.False(t, taskTraceTeamCan(&after, "root", "", "user3", true))
}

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

func TestTaskTraceNewSharedNodeIdentity(t *testing.T) {
	task := Task{ID: 77, UID: "original", Title: "First"}
	key := taskTraceNewSharedNode("share", "bob", "device", task)
	task.Title = "Renamed"
	require.Equal(t, key, taskTraceNewSharedNode("share", "DOMAIN\\Bob", "device", task))
	require.NotEqual(t, key, taskTraceNewSharedNode("another", "bob", "device", task))
	require.NotEqual(t, key, taskTraceNewSharedNode("share", "bob", "second", task))
	require.NotEqual(t, key, taskTraceNewSharedNode("share", "carol", "device", task))
	task.UID = "reused-id"
	require.NotEqual(t, key, taskTraceNewSharedNode("share", "bob", "device", task))
}

func TestTaskTraceImportInterruptedBeforeCommit(t *testing.T) {
	db.LoadAndAssertFixtures(t)
	repository := t.TempDir()
	t.Setenv("TASKTRACE_TEAM_ROOT", repository)
	t.Setenv("TASKTRACE_DATA_ROOT", t.TempDir())
	actor := &user.User{ID: 1, Username: "user1"}
	binding := TaskTraceTeamBinding{Repository: repository, ShareID: "retry", Secret: "test"}
	base := TaskTraceTeamBase{Title: "Shared task", Status: TaskStatusTodo}
	manifest := TaskTraceTeamManifest{
		Schema: taskTraceTeamSchema, ShareID: binding.ShareID, RootNode: "root", Owner: "user2", Members: []string{"user1", "user2"},
		TokenHash: taskTraceTeamTokenHash(binding.Secret), Base: map[string]TaskTraceTeamBase{"root": base},
		Permissions: map[string][]TaskTraceTeamMemberPermission{
			"root": {{Username: "user2", Owner: true, Read: true, Write: true}, {Username: "user1", Read: true, Write: true}},
		},
	}
	path := filepath.Join(taskTraceTeamShareDir(repository, binding.ShareID), "manifest.json")
	require.NoError(t, taskTraceTeamWriteManifest(path, &manifest))
	owner := TaskTraceTeamSnapshot{Schema: taskTraceTeamSchema, ShareID: binding.ShareID, Actor: "user2", DeviceID: "owner", Base: manifest.Base,
		Tasks: []TaskTraceTeamTask{{NodeID: "root", Title: base.Title, Status: base.Status}}}
	require.NoError(t, taskTraceTeamWriteSnapshot(&binding, owner))
	request := TaskTraceTeamImportRequest{ProjectID: 1, Link: taskTraceTeamEncodeLink(repository, binding.ShareID, binding.Secret)}

	// The state file and journal both exist, but the process exits before commit.
	s := db.NewSession()
	defer s.Close()
	result, err := TaskTraceTeamImport(s, actor, request)
	require.NoError(t, err)
	require.Len(t, result.Bindings, 1)
	lostID := result.Bindings[0].RootTaskID
	require.NoError(t, s.Rollback())
	state, err := taskTraceTeamLoadState()
	require.NoError(t, err)
	require.Empty(t, state.Bindings)

	// Explicitly reuse the imported row's numeric ID with a different UID.
	private := Task{Title: "Personal", ProjectID: 1, UID: "not-shared", ID: lostID}
	write := db.NewSession()
	defer write.Close()
	_, err = write.Insert(&private)
	require.NoError(t, err)
	require.NoError(t, write.Commit())
	state, err = taskTraceTeamLoadState()
	require.NoError(t, err)
	require.Empty(t, state.Bindings)

	retry := db.NewReadSession()
	defer retry.Close()
	result, err = TaskTraceTeamImport(retry, actor, request)
	require.NoError(t, err)
	require.False(t, retry.IsInTx())
	require.Len(t, result.Bindings, 1)
	require.NotEqual(t, lostID, result.Bindings[0].RootTaskID)
	state, err = taskTraceTeamLoadState()
	require.NoError(t, err)
	require.Len(t, state.Bindings, 1)
	require.Empty(t, state.Bindings[0].PendingRootUID)
	require.Equal(t, map[string]int64{"root": result.Bindings[0].RootTaskID}, state.Bindings[0].NodeTasks)
	local, err := GetTaskByIDSimple(retry, lostID)
	require.NoError(t, err)
	require.Equal(t, "Personal", local.Title)
}

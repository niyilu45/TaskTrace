// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"path/filepath"
	"testing"
	"time"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/events"
	"code.vikunja.io/api/pkg/user"
	"github.com/stretchr/testify/require"
	"xorm.io/builder"
)

func TestTaskTraceTeamSyncAccountAliases(t *testing.T) {
	for _, receiver := range []string{"user1", "user2"} {
		t.Run(receiver, func(t *testing.T) {
			db.LoadAndAssertFixtures(t)
			t.Setenv("TASKTRACE_DATA_ROOT", t.TempDir())
			repository := t.TempDir()
			t.Setenv("TASKTRACE_TEAM_ROOT", repository)
			actor := &user.User{ID: 1, Username: receiver}
			sender := "user2"
			if receiver == "user2" {
				actor.ID = 2
				sender = "user1"
			}
			s := db.NewSession()
			project := &Project{Title: "Receiver"}
			require.NoError(t, project.Create(s, actor))
			task := &Task{Title: "Shared task", ProjectID: project.ID}
			require.NoError(t, task.Create(s, actor))
			require.NoError(t, s.Commit())
			require.NoError(t, s.Close())
			binding := TaskTraceTeamBinding{Repository: repository, ShareID: "aliases", Secret: "test", Owner: "user1", RootTaskID: task.ID, ProjectID: project.ID,
				NodeTasks: map[string]int64{"root": task.ID}, Base: map[string]TaskTraceTeamBase{"root": {Title: task.Title, Status: TaskStatusTodo, CompletionKnown: true}}}
			manifest := TaskTraceTeamManifest{Schema: taskTraceTeamSchema, ShareID: binding.ShareID, RootNode: "root", Owner: "user1", Members: []string{`CHINA\user1`, "user2@example.test"}, TokenHash: taskTraceTeamTokenHash(binding.Secret), Base: binding.Base,
				Permissions: map[string][]TaskTraceTeamMemberPermission{"root": {{Username: "user1", Read: true, Write: true, Owner: true}, {Username: "user2", Read: true, Write: true}}}}
			require.NoError(t, taskTraceTeamWriteJSON(filepath.Join(taskTraceTeamShareDir(repository, binding.ShareID), "manifest.json"), manifest))
			require.NoError(t, taskTraceTeamSaveState(taskTraceTeamState{Schema: taskTraceTeamSchema, DeviceID: receiver, Bindings: []TaskTraceTeamBinding{binding}}))
			now := time.Now().UTC().Truncate(time.Second)
			remote := TaskTraceTeamSnapshot{Schema: taskTraceTeamSchema, ShareID: binding.ShareID, Actor: sender, DeviceID: sender, Updated: now, Base: binding.Base,
				Tasks: []TaskTraceTeamTask{{NodeID: "root", Title: task.Title, Status: TaskStatusTodo,
					Comments: []TaskTraceTeamComment{{ID: "new-progress", Author: sender, Body: "<h3>Daily progress</h3><p>New member update</p>", Created: now, Updated: now}}}}}
			require.NoError(t, taskTraceTeamWriteSnapshot(&binding, remote))
			for range 2 {
				sync := db.NewSession()
				status, err := TaskTraceTeamSync(sync, actor)
				require.NoError(t, err)
				require.Empty(t, status.Bindings[0].LastError)
				require.Equal(t, repository, status.Bindings[0].Repository)
				require.Equal(t, binding.ShareID, status.Bindings[0].ShareID)
				require.NoError(t, sync.Commit())
				require.NoError(t, sync.Close())
			}
			read := db.NewReadSession()
			defer read.Close()
			var comments []*TaskComment
			require.NoError(t, read.Where("task_id = ?", task.ID).Find(&comments))
			require.Len(t, comments, 1)
			require.Contains(t, comments[0].Comment, "New member update")
		})
	}
}

func TestTaskTraceTeamValidateBindingRejectsOtherAccounts(t *testing.T) {
	binding := TaskTraceTeamBinding{Repository: t.TempDir(), ShareID: "membership", Secret: "test"}
	manifest := TaskTraceTeamManifest{Schema: taskTraceTeamSchema, ShareID: binding.ShareID, TokenHash: taskTraceTeamTokenHash(binding.Secret), Members: []string{`CHINA\user1`, "user2@example.test"}}
	require.NoError(t, taskTraceTeamWriteJSON(filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "manifest.json"), manifest))
	require.NoError(t, taskTraceTeamValidateBinding(&binding, "USER1"))
	require.NoError(t, taskTraceTeamValidateBinding(&binding, "user2"))
	require.Error(t, taskTraceTeamValidateBinding(&binding, "user3"))
	binding.Secret = "incorrect"
	require.Error(t, taskTraceTeamValidateBinding(&binding, "user1"))
}

func TestTaskTraceTeamSyncBusyLaterBindingDoesNotBlockSharedNoteSave(t *testing.T) {
	if db.GetDialect() != builder.SQLITE {
		t.Skip("uses SQLite's database-wide writer lock")
	}
	db.LoadAndAssertFixtures(t)
	repository := t.TempDir()
	t.Setenv("TASKTRACE_DATA_ROOT", t.TempDir())
	t.Setenv("TASKTRACE_TEAM_ROOT", repository)
	actor := &user.User{ID: 1, Username: "user1"}
	owner := &user.User{ID: 2, Username: "user2"}
	state := taskTraceTeamState{Schema: taskTraceTeamSchema, DeviceID: "local"}
	s := db.NewSession()
	defer s.Close()
	defer events.CleanupPending(s)
	for _, shareID := range []string{"first", "busy-second"} {
		root := &Task{Title: "Shared " + shareID, ProjectID: 1}
		require.NoError(t, root.Create(s, actor))
		binding := TaskTraceTeamBinding{
			Repository: repository,
			ShareID:    shareID,
			Secret:     "test",
			Owner:      owner.Username,
			Members:    []string{owner.Username, actor.Username},
			RootTaskID: root.ID,
			ProjectID:  root.ProjectID,
			NodeTasks:  map[string]int64{"root": root.ID},
			Base:       map[string]TaskTraceTeamBase{"root": {Title: root.Title, Status: TaskStatusTodo, CompletionKnown: true}},
		}
		manifest := TaskTraceTeamManifest{
			Schema:    taskTraceTeamSchema,
			ShareID:   shareID,
			RootNode:  "root",
			Owner:     binding.Owner,
			Members:   binding.Members,
			TokenHash: taskTraceTeamTokenHash(binding.Secret),
			Base:      binding.Base,
			Permissions: map[string][]TaskTraceTeamMemberPermission{"root": {
				{Username: owner.Username, Owner: true, Read: true, Write: true},
				{Username: actor.Username, Read: true, Write: true},
			}},
		}
		require.NoError(t, taskTraceTeamWriteJSON(filepath.Join(taskTraceTeamShareDir(repository, shareID), "manifest.json"), &manifest))
		state.Bindings = append(state.Bindings, binding)
	}
	first, second := &state.Bindings[0], &state.Bindings[1]
	body := taskTraceTeamOutstandingHTML(map[string]string{"one": `<p>Follow up</p><aside data-tasktrace-outstanding-note="true" hidden><p>Original note</p></aside>`}, nil)
	original := &TaskComment{TaskID: first.RootTaskID, Comment: body}
	require.NoError(t, original.Create(s, owner))
	require.NoError(t, s.Commit())
	require.NoError(t, taskTraceTeamSaveState(state))
	remoteTitle := "First task changed by another user"
	remote := TaskTraceTeamSnapshot{
		Schema:   taskTraceTeamSchema,
		ShareID:  first.ShareID,
		Actor:    owner.Username,
		DeviceID: "remote",
		Updated:  time.Now().UTC(),
		Base:     first.Base,
		Tasks:    []TaskTraceTeamTask{{NodeID: "root", Title: remoteTitle, Status: TaskStatusTodo, Outstanding: body}},
	}
	require.NoError(t, taskTraceTeamWriteSnapshot(first, remote))
	releaseSecond, err := taskTraceTeamAcquireShareLock(second)
	require.NoError(t, err)

	var syncErr error
	var status *TaskTraceTeamStatus
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		background := db.NewSession()
		defer background.Close()
		defer events.CleanupPending(background)
		status, syncErr = TaskTraceTeamSync(background, actor, true)
		if syncErr == nil {
			syncErr = background.Commit()
		}
	}()
	defer func() {
		releaseSecond()
		<-finished
	}()
	// Leave the second share locked throughout the first synchronization and
	// foreground write. The foreground must not wait for that share to unlock.
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("locked second share prevented SQLite's first merge from committing before the foreground write deadline")
	}
	require.NoError(t, syncErr)
	require.Len(t, status.Bindings, 2)
	require.Empty(t, status.Bindings[0].LastError)
	require.Contains(t, status.Bindings[1].LastError, "another computer is updating")

	foreground := db.NewSession()
	defer foreground.Close()
	defer events.CleanupPending(foreground)
	require.NoError(t, db.ReserveWrite(foreground), "waiting on the second share must not prevent saving a note on the first task")
	current, err := taskTraceReadOutstanding(foreground, first.RootTaskID)
	require.NoError(t, err)
	require.NotNil(t, current.comment)
	editedBody := taskTraceTeamOutstandingHTML(map[string]string{"one": `<p>Follow up</p><aside data-tasktrace-outstanding-note="true" hidden><p>Saved while second share is busy</p></aside>`}, nil)
	update := &TaskComment{ID: current.comment.ID, TaskID: first.RootTaskID, Comment: editedBody}
	allowed, err := update.CanUpdate(foreground, actor)
	require.NoError(t, err)
	require.True(t, allowed)
	require.NoError(t, update.Update(foreground, actor))
	require.NoError(t, foreground.Commit())
	read := db.NewReadSession()
	defer read.Close()
	stored, err := GetTaskByIDSimple(read, first.RootTaskID)
	require.NoError(t, err)
	require.Equal(t, remoteTitle, stored.Title)
	current, err = taskTraceReadOutstanding(read, first.RootTaskID)
	require.NoError(t, err)
	require.Contains(t, current.original, "Saved while second share is busy")

	releaseSecond()
	nextSync := db.NewSession()
	defer nextSync.Close()
	defer events.CleanupPending(nextSync)
	status, err = TaskTraceTeamSync(nextSync, actor, true)
	require.NoError(t, err)
	require.Empty(t, status.Bindings[1].LastError, "deferred binding must sync on next round")
	require.NoError(t, nextSync.Commit())
}

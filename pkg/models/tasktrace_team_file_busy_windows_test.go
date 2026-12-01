//go:build windows

// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"encoding/json"
	"net/http"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"code.vikunja.io/api/pkg/db"
	"github.com/stretchr/testify/require"
)

func holdTeamStateFile(t *testing.T) func() {
	t.Helper()
	path, err := syscall.UTF16PtrFromString(taskTraceTeamStatePath())
	require.NoError(t, err)
	handle, err := syscall.CreateFile(path, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err)
	var once sync.Once
	release := func() { once.Do(func() { _ = syscall.CloseHandle(handle) }) }
	t.Cleanup(release)
	return release
}

func TestTaskTraceTeamMemberSaveDuringBriefFileLock(t *testing.T) {
	actor, _, _, _ := taskTraceSharedParentForSubtask(t, true)
	before, err := os.ReadFile(taskTraceTeamStatePath())
	require.NoError(t, err)
	release := holdTeamStateFile(t)
	released := make(chan struct{})
	go func() { time.Sleep(60 * time.Millisecond); release(); close(released) }()
	s := db.NewSession()
	defer s.Close()
	comment := &TaskComment{TaskID: 1, Comment: `<h3 data-tasktrace-comment-type="outstanding">Shared list</h3><ul><li data-id="one">Member item without daily progress</li></ul>`}
	allowed, err := comment.CanCreate(s, actor)
	<-released
	require.NoError(t, err, "a brief Windows sharing violation must not fail the member save")
	require.True(t, allowed)
	require.NoError(t, comment.Create(s, actor))
	require.NoError(t, s.Commit())
	after, err := os.ReadFile(taskTraceTeamStatePath())
	require.NoError(t, err)
	require.Equal(t, before, after, "permission checks must not reset or rewrite collaboration state")
}

func TestTaskTraceTeamMemberSavePersistentFileLock(t *testing.T) {
	actor, _, _, _ := taskTraceSharedParentForSubtask(t, true)
	before, err := os.ReadFile(taskTraceTeamStatePath())
	require.NoError(t, err)
	release := holdTeamStateFile(t)
	s := db.NewSession()
	defer s.Close()
	start := time.Now()
	allowed, err := (&TaskComment{TaskID: 1}).CanCreate(s, actor)
	release()
	require.False(t, allowed)
	var busy ErrTaskTraceTeamFileBusy
	require.ErrorAs(t, err, &busy)
	require.Equal(t, http.StatusServiceUnavailable, busy.HTTPError().HTTPCode)
	require.Equal(t, 5032, busy.HTTPError().Code)
	require.Less(t, time.Since(start), 2*time.Second, "a locked file must not hang saving")
	after, err := os.ReadFile(taskTraceTeamStatePath())
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestTaskTraceTeamReadOnlyMemberAfterBriefFileLock(t *testing.T) {
	actor, _, _, _ := taskTraceSharedParentForSubtask(t, false)
	release := holdTeamStateFile(t)
	done := make(chan struct{})
	go func() { time.Sleep(60 * time.Millisecond); release(); close(done) }()
	s := db.NewSession()
	defer s.Close()
	allowed, err := (&TaskComment{TaskID: 1}).CanCreate(s, actor)
	<-done
	require.NoError(t, err)
	require.False(t, allowed, "retrying file reads must not bypass live task permissions")
}

func TestTaskTraceTeamCorruptStateIsNotReset(t *testing.T) {
	_, _, _, _ = taskTraceSharedParentForSubtask(t, true)
	original := []byte(`{"bindings":[`)
	require.NoError(t, os.WriteFile(taskTraceTeamStatePath(), original, 0o600))
	_, err := taskTraceTeamLoadState()
	var syntax *json.SyntaxError
	require.ErrorAs(t, err, &syntax)
	actual, err := os.ReadFile(taskTraceTeamStatePath())
	require.NoError(t, err)
	require.Equal(t, original, actual)
}

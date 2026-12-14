//go:build windows

// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"code.vikunja.io/api/pkg/db"
	"github.com/stretchr/testify/require"
)

func holdTeamFile(t *testing.T, filename string) func() {
	t.Helper()
	path, err := syscall.UTF16PtrFromString(filename)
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
	release := holdTeamFile(t, taskTraceTeamStatePath())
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
	release := holdTeamFile(t, taskTraceTeamStatePath())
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
	release := holdTeamFile(t, taskTraceTeamStatePath())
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

func TestTaskTraceTeamMemberSaveManifestBusy(t *testing.T) {
	actor, _, manifest, path := taskTraceSharedParentForSubtask(t, true)
	release := holdTeamFile(t, path)
	s := db.NewSession()
	defer s.Close()
	start := time.Now()
	allowed, err := (&TaskComment{TaskID: 1}).CanCreate(s, actor)
	release()
	require.False(t, allowed)
	var busy ErrTaskTraceTeamFileBusy
	require.ErrorAs(t, err, &busy, "a temporarily locked permission manifest must not be reported as missing write permission")
	require.Equal(t, http.StatusServiceUnavailable, busy.HTTPError().HTTPCode)
	require.Less(t, time.Since(start), 2*time.Second)
	allowed, err = (&TaskComment{TaskID: 1}).CanCreate(s, actor)
	require.NoError(t, err)
	require.True(t, allowed, "permission must recover without restarting the editor")
	manifest.Permissions["root"][1].Write = false
	require.NoError(t, taskTraceTeamWriteJSON(path, &manifest))
	allowed, err = (&TaskComment{TaskID: 1}).CanCreate(s, actor)
	require.NoError(t, err)
	require.False(t, allowed, "a real permission revocation must still be enforced")
}

func TestTaskTraceTeamMemberSaveManifestBriefLock(t *testing.T) {
	actor, _, _, path := taskTraceSharedParentForSubtask(t, true)
	release := holdTeamFile(t, path)
	done := make(chan struct{})
	go func() { time.Sleep(60 * time.Millisecond); release(); close(done) }()
	s := db.NewSession()
	defer s.Close()
	comment := &TaskComment{
		TaskID:  1,
		Comment: `<h3 data-tasktrace-comment-type="outstanding">Shared list</h3><ul><li data-id="manifest-save">Member save during permission file replacement</li></ul>`,
	}
	allowed, err := comment.CanCreate(s, actor)
	<-done
	require.NoError(t, err)
	require.True(t, allowed)
	require.NoError(t, comment.Create(s, actor))
	require.NoError(t, s.Commit())
}

func TestTaskTraceTeamAtomicPublishDuringWindowsRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "member.json")
	require.NoError(t, taskTraceTeamWriteJSON(path, "before"))
	read := func(want string) {
		t.Helper()
		var value string
		require.NoError(t, taskTraceTeamReadJSON(path, &value))
		require.Equal(t, want, value)
		leftovers, err := filepath.Glob(path + ".tmp-*")
		require.NoError(t, err)
		require.Empty(t, leftovers)
	}

	// The previous version must survive if a reader never releases its file.
	release := holdTeamFile(t, path)
	start := time.Now()
	err := taskTraceTeamWriteJSON(path, "blocked")
	release()
	require.Error(t, err)
	require.Less(t, time.Since(start), 2*time.Second)
	read("before")

	release = holdTeamFile(t, path)
	go func() {
		time.Sleep(70 * time.Millisecond)
		release()
	}()
	require.NoError(t, taskTraceTeamWriteJSON(path, "after"))
	read("after")
}

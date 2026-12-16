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
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTaskTraceShareLockRetryBudget(t *testing.T) {
	pass := &taskTraceSyncPass{waiting: make(map[string]bool)}
	require.False(t, pass.deferLock("missing", os.ErrNotExist))
	for _, code := range []syscall.Errno{5, 32, 33} {
		id := code.Error()
		err := &os.PathError{Op: "open", Path: ".tasktrace-write.lock", Err: code}
		for range taskTraceLockRetryLimit {
			require.True(t, pass.deferLock(id, err))
			require.True(t, pass.waiting[id])
			pass.waiting = make(map[string]bool)
		}
		require.False(t, pass.deferLock(id, err))
		require.Empty(t, pass.waiting)
		require.True(t, pass.deferLock(id, errTaskTraceShareBusy))
	}
	pass.waiting = nil
	require.False(t, pass.deferLock("deadline", errTaskTraceShareBusy))
	require.False(t, pass.deferLock("deadline", syscall.Errno(5)))
	require.False(t, (*taskTraceSyncPass)(nil).deferLock("transaction", syscall.Errno(32)))
}

func TestTaskTraceShareLockReleaseWhileOpen(t *testing.T) {
	binding := &TaskTraceTeamBinding{Repository: t.TempDir(), ShareID: "test"}
	dir := taskTraceTeamShareDir(binding.Repository, binding.ShareID)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	path := filepath.Join(dir, ".tasktrace-write.lock")
	release, err := taskTraceTeamAcquireShareLock(binding)
	require.NoError(t, err)
	defer release()
	reader, err := os.Open(path)
	require.NoError(t, err)
	closed := make(chan error, 1)
	time.AfterFunc(15*time.Millisecond, func() { closed <- reader.Close() })
	release()
	require.NoError(t, <-closed)
	require.NoFileExists(t, path)

	// A delayed cleanup from the previous writer cannot remove a new token.
	require.NoError(t, os.WriteFile(path, []byte("replacement\n"), 0o600))
	taskTraceTeamReleaseShareLock(path, "previous")
	release()
	_, err = taskTraceTeamAcquireShareLockWithin(binding, 0)
	require.ErrorIs(t, err, errTaskTraceShareBusy)
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "replacement\n", string(content))
}

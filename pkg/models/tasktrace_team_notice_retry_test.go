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
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestTaskTraceTeamNoticeRetryReceipts(t *testing.T) {
	binding := TaskTraceTeamBinding{
		Repository: t.TempDir(), ShareID: uuid.NewString(), Notify: true,
		Members: []string{"alice", "bob", "carol"}, LastSnapshotHash: "previous",
	}
	manifest := TaskTraceTeamManifest{Owner: "alice", Members: binding.Members}
	dir := filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "notifications")
	blocked := filepath.Join(dir, "carol")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(blocked, []byte("temporarily offline"), 0o600))

	deliver := func(id string, previous map[string]bool) map[string]bool {
		// A rolled-back transaction starts with the same pending row.
		entry := taskTracePendingNotice{
			Members: binding.Members,
			Notice: TaskTraceTeamNotification{
				ID: id, Actor: "alice", ShareID: binding.ShareID,
				NodeID: "root", SharedCommentID: "same-comment",
			},
		}
		binding.PendingNotices = []taskTracePendingNotice{entry}
		return taskTraceTeamPublishNotices(nil, &binding, &manifest, "device", "alice", nil, TaskTraceTeamSnapshot{}, nil, previous)
	}

	id := uuid.NewString()
	receipts := deliver(id, nil) // Older journals have no receipts.
	require.Len(t, receipts, 1)
	require.Len(t, binding.PendingNotices, 1)
	require.Equal(t, []string{"carol"}, binding.PendingNotices[0].Members)
	first := filepath.Join(dir, "bob", id+".json")
	require.NoError(t, os.Remove(first))
	require.NoError(t, os.Remove(blocked))

	receipts = deliver(id, receipts)
	require.Len(t, receipts, 2)
	require.Empty(t, binding.PendingNotices)
	require.NoFileExists(t, first)
	require.NoError(t, os.Remove(filepath.Join(blocked, id+".json")))
	require.Equal(t, receipts, deliver(id, receipts))
	require.NoFileExists(t, first)
	require.NoFileExists(t, filepath.Join(blocked, id+".json"))

	// A later correction must reach both inboxes, even for the same row.
	fresh := uuid.NewString()
	require.Len(t, deliver(fresh, receipts), 2, "receipts should cover only the retried batch")
	for _, member := range []string{"bob", "carol"} {
		require.FileExists(t, filepath.Join(dir, member, fresh+".json"))
	}
}

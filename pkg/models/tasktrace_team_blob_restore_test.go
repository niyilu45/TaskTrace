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
	"io"
	"strings"
	"testing"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/events"
	"code.vikunja.io/api/pkg/files"
	"code.vikunja.io/api/pkg/user"

	"github.com/stretchr/testify/require"
)

func TestTaskTraceTeamVerifiedBlobRecovery(t *testing.T) {
	db.LoadAndAssertFixtures(t)
	s := db.NewSession()
	defer s.Close()
	defer events.CleanupPending(s)
	attachment := &TaskAttachment{TaskID: 2}
	require.NoError(t, attachment.NewAttachment(s, strings.NewReader("image"), "photo.png", 5, &user.User{ID: 1}))
	binding := &TaskTraceTeamBinding{
		Repository: t.TempDir(),
		ShareID:    "test-share",
		Secret:     "test-only",
		Owner:      "alice",
		RootTaskID: 2,
		NodeTasks:  map[string]int64{"root": 2},
	}
	manifest := &TaskTraceTeamManifest{
		ShareID:   binding.ShareID,
		Owner:     binding.Owner,
		TokenHash: taskTraceTeamTokenHash(binding.Secret),
		Members:   []string{"alice", "bob"},
		RootNode:  "root",
	}
	rows, err := taskTraceTeamExportAttachments(s, binding, 2, "root")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	previous := TaskTraceTeamSnapshot{
		Schema:   taskTraceTeamSchema,
		ShareID:  binding.ShareID,
		DeviceID: "pc",
		Actor:    "bob",
		Tasks: []TaskTraceTeamTask{{
			NodeID:      "root",
			Attachments: rows,
			Outstanding: taskTraceTeamOutstandingHTML(map[string]string{
				"x": `<img src="tasktrace-team-attachment:` + rows[0].ID + `"/>`,
			}, nil),
		}},
	}
	require.NoError(t, taskTraceTeamWriteSnapshot(binding, previous))
	binding.LastSnapshotHash = taskTraceTeamSnapshotHash(previous)
	require.NoError(t, files.DeleteBlob(attachment.FileID))
	restore := func() error {
		context := &taskTraceBlobRecovery{
			actor:    "bob",
			device:   "pc",
			manifest: manifest,
		}
		_, err := taskTraceTeamExportAttachments(s, binding, 2, "root", context)
		return err
	}
	key := taskTraceTeamLocalAttachmentKey("root", rows[0].ID)
	binding.LocalAttachments[key]++
	require.Error(t, restore())
	binding.LocalAttachments[key] = attachment.ID
	binding.NodeTasks["root"] = 7
	require.Error(t, restore())
	binding.NodeTasks["root"] = 2
	binding.LastSnapshotHash = "wrong checkpoint"
	require.Error(t, restore())
	binding.LastSnapshotHash = taskTraceTeamSnapshotHash(previous)
	manifest.Members = []string{"alice"}
	require.Error(t, restore())
	manifest.Members = []string{"alice", "bob"}
	manifest.Permissions = map[string][]TaskTraceTeamMemberPermission{
		"root/outstanding/x": {{Username: "bob"}},
	}
	require.NoError(t, restore(), "a revoked item must not prevent the permission update")
	require.True(t, files.IsErrFileDoesNotExist(attachment.File.LoadFileByID()))
	delete(manifest.Permissions, "root/outstanding/x")
	require.NoError(t, restore())
	require.NoError(t, attachment.File.LoadFileByID())
	defer attachment.File.File.Close()
	recovered, err := io.ReadAll(attachment.File.File)
	require.NoError(t, err)
	require.Equal(t, "image", string(recovered))
	require.Equal(t, attachment.ID, binding.LocalAttachments[key])
}

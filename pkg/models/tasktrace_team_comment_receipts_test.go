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
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTaskTracePublishedCommentReceipts(t *testing.T) {
	binding := TaskTraceTeamBinding{ShareID: "shared", Repository: t.TempDir(), NodeTasks: map[string]int64{"root": 1}}
	path := filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "manifest.json")
	manifest := TaskTraceTeamManifest{
		Schema: taskTraceTeamSchema, ShareID: binding.ShareID, RootNode: "root", Owner: "owner",
		Members:     []string{"owner", "bob", "reader"},
		Permissions: map[string][]TaskTraceTeamMemberPermission{},
		Base:        map[string]TaskTraceTeamBase{"root": {Title: "Shared"}},
	}
	grant := func(read, write bool) {
		t.Helper()
		manifest.Permissions["root"] = []TaskTraceTeamMemberPermission{
			{Username: "owner", Owner: true, Read: true, Write: true},
			{Username: "bob", Read: read, Write: write},
			{Username: "reader", Read: true},
		}
		require.NoError(t, taskTraceTeamWriteManifest(path, &manifest))
		manifest = TaskTraceTeamManifest{}
		require.NoError(t, taskTraceTeamReadManifest(path, &manifest))
	}
	grant(true, true)
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	file := TaskTraceTeamAttachment{ID: "file", SourceTaskID: 5, SourceAttachmentID: 7}
	first := TaskTraceTeamComment{ID: "one", Author: "bob", Body: `<p>Original</p><img src="/api/v2/tasks/5/attachments/7">`, Updated: now, Edits: taskTraceDiscussionEdits{"pc": 1}}
	second := TaskTraceTeamComment{ID: "two", Author: "bob", Body: `<h3>每日进展 · 2026-12-16</h3><p>Progress</p>`, Updated: now} //nolint:gosmopolitan
	deleted := TaskTraceTeamComment{ID: "three", Author: "bob", Deleted: true, Updated: now}
	task := TaskTraceTeamTask{NodeID: "root", Title: "Ignored", Comments: []TaskTraceTeamComment{first, second, deleted}, Attachments: []TaskTraceTeamAttachment{file}}
	snapshot := TaskTraceTeamSnapshot{Schema: taskTraceTeamSchema, ShareID: binding.ShareID, Actor: "bob", DeviceID: "pc", Tasks: []TaskTraceTeamTask{task}}
	require.NoError(t, taskTraceTeamWriteSnapshot(&binding, snapshot))
	grant(true, false)
	require.Len(t, manifest.AcceptedComments, 3)
	filter := func(input TaskTraceTeamSnapshot) TaskTraceTeamTask {
		t.Helper()
		views := taskTraceTeamFilterSnapshotsPermissions([]TaskTraceTeamSnapshot{input}, &binding, &manifest)
		require.Len(t, views, 1)
		require.Len(t, views[0].Tasks, 1)
		return views[0].Tasks[0]
	}
	original := filter(snapshot)
	require.Equal(t, "Shared", original.Title)
	require.Equal(t, task.Comments, original.Comments)

	// A later poll can legitimately add rows and reassign attachment IDs.
	// Match each event independently, never attest a whole device or ID.
	candidate := snapshot
	candidate.Tasks = slices.Clone(snapshot.Tasks)
	mutable := &candidate.Tasks[0]
	mutable.Comments = append(slices.Clone(task.Comments), TaskTraceTeamComment{ID: "extra", Body: "<p>Unauthorized</p>"})
	mutable.Attachments = slices.Clone(task.Attachments)
	mutable.Attachments[0].SourceAttachmentID = 8
	mutable.Comments[0].Body = `<p>Original</p><img src="/api/v2/tasks/5/attachments/8">`
	require.Equal(t, mutable.Comments[:3], filter(candidate).Comments)
	mutable.Attachments[0].ID = "substitute"
	require.Equal(t, []TaskTraceTeamComment{second, deleted}, filter(candidate).Comments)
	mutable.Comments[1].Updated = now.Add(time.Second)
	mutable.Comments[2].Deleted = false
	require.Empty(t, filter(candidate).Comments)
	for _, mutate := range []func(*TaskTraceTeamComment){
		func(c *TaskTraceTeamComment) { c.Body = "Different" },
		func(c *TaskTraceTeamComment) { c.Deleted = true },
		func(c *TaskTraceTeamComment) { c.Author = "owner" },
		func(c *TaskTraceTeamComment) { c.Edits = taskTraceDiscussionEdits{"pc": 2} },
	} {
		mutable.Comments[0] = first
		mutable.Attachments[0] = file
		mutate(&mutable.Comments[0])
		require.Empty(t, filter(candidate).Comments)
	}
	for _, change := range []func(*TaskTraceTeamSnapshot){
		func(s *TaskTraceTeamSnapshot) { s.Actor = "reader" },
		func(s *TaskTraceTeamSnapshot) { s.DeviceID = "other-computer" },
		func(s *TaskTraceTeamSnapshot) { s.ShareID = "different-share" },
	} {
		other := snapshot
		change(&other)
		require.Empty(t, filter(other).Comments)
	}
	grant(false, false)
	mutable.Comments = task.Comments
	mutable.Attachments = []TaskTraceTeamAttachment{file, {ID: "unrelated"}}
	mutable.ParentNode = "foreign-parent"
	mutable.RemovedItems = []string{"forged"}
	revoked := filter(candidate)
	require.Equal(t, task.Comments, revoked.Comments)
	require.Empty(t, revoked.ParentNode)
	require.Empty(t, revoked.RemovedItems)
	require.Equal(t, []TaskTraceTeamAttachment{file}, revoked.Attachments)
	grant(true, true)
	require.Empty(t, manifest.AcceptedComments)
	grant(true, false)
	require.Len(t, manifest.AcceptedComments, 3)
}

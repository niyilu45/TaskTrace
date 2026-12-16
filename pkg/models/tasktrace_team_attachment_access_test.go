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
	"bytes"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"testing"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/user"
	"github.com/stretchr/testify/require"
	"xorm.io/xorm"
)

func TestTaskTraceTeamAttachmentAccessPersonal(t *testing.T) {
	db.LoadAndAssertFixtures(t)
	s := db.NewSession()
	defer s.Close()
	task := &TaskAttachment{TaskID: 13}
	ok, err := task.CanCreate(s, &user.User{ID: 3, Username: "user3"})
	require.NoError(t, err)
	require.True(t, ok)
	share := &LinkSharing{ID: 2, Hash: "test2", ProjectID: 2, Permission: PermissionWrite}
	ok, err = task.CanCreate(s, share)
	require.NoError(t, err)
	require.True(t, ok)
	share.Permission = PermissionRead
	ok, err = task.CanCreate(s, share)
	require.NoError(t, err)
	require.False(t, ok)
}

func TestTaskTraceTeamAttachmentAccessUpload(t *testing.T) {
	peers := taskTraceLifecyclePeers(t)
	owner, member := peers[0], peers[1]
	taskID := member.binding.RootTaskID
	path := filepath.Join(taskTraceTeamShareDir(owner.binding.Repository, owner.binding.ShareID), "manifest.json")
	var manifest TaskTraceTeamManifest
	require.NoError(t, taskTraceTeamReadManifest(path, &manifest))
	member.edit(t, func(s *xorm.Session) {
		file := &TaskAttachment{TaskID: taskID}
		ok, err := file.CanCreate(s, member.actor)
		require.NoError(t, err)
		require.True(t, ok)
		member.list(t, s, "root", func(items map[string]string) { items["existing"] = "memo" })
	})
	member.sync(t)
	require.NoError(t, taskTraceTeamReadManifest(path, &manifest))
	for _, key := range []string{"root", "root/outstanding/existing"} {
		for i := range manifest.Permissions[key] {
			if manifest.Permissions[key][i].Username == member.actor.Username {
				manifest.Permissions[key][i].Write = false
			}
		}
	}
	manifest.Permissions["root/outstanding/gone"] = manifest.Permissions["child"]
	require.NoError(t, taskTraceTeamWriteManifest(path, &manifest))
	member.edit(t, func(s *xorm.Session) {
		file := &TaskAttachment{TaskID: taskID}
		ok, err := file.CanCreate(s, member.actor)
		require.NoError(t, err)
		require.False(t, ok, "an old grant for a deleted item must not enable upload")
		_, _, err = UploadTaskAttachments(s, member.actor, taskID, nil)
		require.True(t, IsErrGenericForbidden(err))
		manifest.Permissions["root/outstanding/existing"] = manifest.Permissions["child"]
		require.NoError(t, taskTraceTeamWriteManifest(path, &manifest))
		ok, err = file.CanCreate(s, member.actor)
		require.NoError(t, err)
		require.True(t, ok, "a writable item on a read-only task must still accept images")
		ok, _ = file.CanCreate(s, &user.User{ID: 3, Username: "user3"})
		require.False(t, ok)
	})
}

func TestTaskTraceTeamAttachmentAccessFiltering(t *testing.T) {
	read := []TaskTraceTeamMemberPermission{{Username: "member", Read: true}}
	write := []TaskTraceTeamMemberPermission{{Username: "member", Read: true, Write: true}}
	manifest := &TaskTraceTeamManifest{Owner: "owner", Permissions: map[string][]TaskTraceTeamMemberPermission{
		"root": read, "root/outstanding/x": write, "root/outstanding/y": read, "child": write,
	}}
	previous := &TaskTraceTeamSnapshot{Tasks: []TaskTraceTeamTask{
		{NodeID: "root", Attachments: []TaskTraceTeamAttachment{{ID: "prior"}}},
		{NodeID: "child", Attachments: []TaskTraceTeamAttachment{{ID: "other-node"}}},
	}}
	visible := TaskTraceTeamSnapshot{Tasks: []TaskTraceTeamTask{
		{NodeID: "root", Attachments: []TaskTraceTeamAttachment{{ID: "downloaded"}}},
	}}
	files := []TaskTraceTeamAttachment{
		{ID: "prior"}, {ID: "downloaded"}, {ID: "allowed", SourceTaskID: 7, SourceAttachmentID: 11},
		{ID: "restricted", SourceTaskID: 7, SourceAttachmentID: 1}, {ID: "other-node"}, {ID: "unreferenced"},
	}
	body := taskTraceTeamOutstandingHTML(map[string]string{
		"x": "heading<aside data-tasktrace-outstanding-note=\"true\"><img src=\"/api/v2/tasks/7/attachments/11\"></aside>",
		"y": "<img src=\"/api/v1/tasks/7/attachments/1\">",
	}, nil)
	current := TaskTraceTeamSnapshot{Actor: "member", Tasks: []TaskTraceTeamTask{
		{NodeID: "root", Attachments: files, Outstanding: body},
		{NodeID: "child", Attachments: files},
	}}
	filtered := current
	require.True(t, taskTraceTeamProtectAttachments(&filtered, manifest, previous, visible))
	require.Equal(t, files[:3], filtered.Tasks[0].Attachments)
	require.Equal(t, files, filtered.Tasks[1].Attachments)
	require.Len(t, current.Tasks[0].Attachments, 6)
	require.False(t, taskTraceTeamProtectAttachments(&filtered, manifest, previous, visible))
	pending := map[string]bool{}
	taskTraceTeamRetainRemovedAttachments(taskTraceRemovedViews{"root": {}, "child": {}}, pending, &current, manifest, previous)
	require.Equal(t, map[string]bool{"root": true}, pending)
	current.Actor = "owner"
	require.False(t, taskTraceTeamProtectAttachments(&current, manifest, nil))
}

func TestTaskTraceTeamAttachmentAccessRevokedBeforeSync(t *testing.T) {
	peers := taskTraceLifecyclePeers(t)
	owner, member := peers[0], peers[1]
	path := filepath.Join(taskTraceTeamShareDir(owner.binding.Repository, owner.binding.ShareID), "manifest.json")
	upload := func(peer *taskTraceSyncPeer, value string) string {
		peer.edit(t, func(s *xorm.Session) {
			file := &TaskAttachment{TaskID: peer.binding.RootTaskID}
			require.NoError(t, file.NewAttachment(s, bytes.NewReader([]byte(value)), "photo.png", uint64(len(value)), peer.actor))
		})
		return taskTraceTeamAttachmentBlobPath(&owner.binding, fmt.Sprintf("%x", sha256.Sum256([]byte(value))))
	}
	grant := func(write bool) {
		var manifest TaskTraceTeamManifest
		require.NoError(t, taskTraceTeamReadManifest(path, &manifest))
		for i := range manifest.Permissions["root"] {
			if manifest.Permissions["root"][i].Username == member.actor.Username {
				manifest.Permissions["root"][i].Write = write
			}
		}
		require.NoError(t, taskTraceTeamWriteManifest(path, &manifest))
	}
	grant(false)
	original := upload(owner, "available to everyone")
	owner.sync(t)
	member.sync(t)
	member.sync(t)
	require.FileExists(t, original)
	grant(true)
	pending := upload(member, "waiting for permission")
	grant(false)
	for range 2 {
		member.edit(t, func(s *xorm.Session) {
			result, err := TaskTraceTeamSync(s, member.actor)
			require.NoError(t, err)
			require.NotEmpty(t, result.Bindings[0].LastError)
			files, err := getTaskAttachmentsByTaskIDs(s, []int64{member.binding.RootTaskID})
			require.NoError(t, err)
			require.Len(t, files, 2)
		})
		require.NoFileExists(t, pending)
		owner.sync(t)
	}
	grant(true)
	member.sync(t)
	owner.sync(t)
	require.FileExists(t, pending)
	owner.edit(t, func(s *xorm.Session) {
		files, err := getTaskAttachmentsByTaskIDs(s, []int64{owner.binding.RootTaskID})
		require.NoError(t, err)
		require.Len(t, files, 2)
	})
}

func TestTaskTraceFileReceipts(t *testing.T) {
	file := TaskTraceTeamAttachment{ID: "saved", Name: "record.png", Size: 25, Mime: "image/png", SourceTaskID: 6, SourceAttachmentID: 1}
	task := TaskTraceTeamTask{NodeID: "node", Attachments: []TaskTraceTeamAttachment{file, {ID: "draft"}}}
	manifest := TaskTraceTeamManifest{ShareID: "share", AcceptedFields: map[string]string{"unrelated": "keep"}}
	snapshot := TaskTraceTeamSnapshot{ShareID: "share", Actor: "bob", DeviceID: "pc"}
	group := taskTraceCommentGrant(snapshot.ShareID, snapshot.Actor, task.NodeID)
	taskTraceAcceptFiles(&manifest, group, snapshot.DeviceID, []TaskTraceTeamAttachment{file})
	accepted := func(s TaskTraceTeamSnapshot, row TaskTraceTeamTask) []TaskTraceTeamAttachment {
		taskTraceFilterPublishedFiles(&manifest, &s, &row, nil)
		return row.Attachments
	}
	require.Equal(t, []TaskTraceTeamAttachment{file}, accepted(snapshot, task))
	require.Len(t, task.Attachments, 2)
	task.Attachments[0].SourceAttachmentID++
	require.Len(t, accepted(snapshot, task), 1, "a local URL renumbering keeps the receipt")
	for _, change := range []func(*TaskTraceTeamSnapshot){
		func(s *TaskTraceTeamSnapshot) { s.Actor = "eve" },
		func(s *TaskTraceTeamSnapshot) { s.DeviceID = "other" },
		func(s *TaskTraceTeamSnapshot) { s.ShareID = "other" },
	} {
		other := snapshot
		change(&other)
		require.Empty(t, accepted(other, task))
	}
	other := task
	other.NodeID = "child"
	require.Empty(t, accepted(snapshot, other))
	for _, change := range []func(*TaskTraceTeamAttachment){
		func(a *TaskTraceTeamAttachment) { a.ID = "substitute" },
		func(a *TaskTraceTeamAttachment) { a.Name = "other.png" },
		func(a *TaskTraceTeamAttachment) { a.Size++ },
		func(a *TaskTraceTeamAttachment) { a.Mime = "text/plain" },
	} {
		other := file
		change(&other)
		require.Empty(t, accepted(snapshot, TaskTraceTeamTask{NodeID: task.NodeID, Attachments: []TaskTraceTeamAttachment{other}}))
	}
	taskTraceResetFileReceipts(&manifest, map[string]bool{group: false})
	require.Empty(t, accepted(snapshot, task))
	require.Equal(t, map[string]string{"unrelated": "keep"}, manifest.AcceptedFields)
}

func TestTaskTracePublishedFilesUseApprovedReferences(t *testing.T) {
	snapshot := TaskTraceTeamSnapshot{Actor: "editor", DeviceID: "desktop", ShareID: "team"}
	manifest := TaskTraceTeamManifest{
		ShareID: "team",
		Permissions: map[string][]TaskTraceTeamMemberPermission{
			"root":                  {{Username: "editor", Read: true}},
			"root/outstanding/mine": {{Username: "editor", Read: true, Write: true}},
		},
	}
	items := map[string]string{"mine": "<img src='/api/v1/tasks/5/attachments/11'>", "other": "<img src='/api/v1/tasks/5/attachments/1'>"}
	row := TaskTraceTeamTask{
		NodeID:      "root",
		Description: "<img src='tasktrace-team-attachment:shared'>",
		Outstanding: taskTraceTeamOutstandingHTML(items, nil),
		Comments: []TaskTraceTeamComment{
			{Body: "<img src='/api/v2/tasks/5/attachments/12'>"},
			{Body: "<img src='/api/v1/tasks/5/attachments/13'>", Deleted: true},
		},
		Attachments: []TaskTraceTeamAttachment{
			{ID: "shared"},
			{ID: "allowed", SourceTaskID: 5, SourceAttachmentID: 11},
			{ID: "approved-comment", SourceTaskID: 5, SourceAttachmentID: 12},
			{ID: "removed", SourceTaskID: 5, SourceAttachmentID: 13},
			{ID: "same-number", SourceTaskID: 5, SourceAttachmentID: 1},
			{ID: "uncommitted"},
		},
	}
	files := row.Attachments
	taskTraceFilterPublishedFiles(&manifest, &snapshot, &row, items)
	require.Equal(t, files[:3], row.Attachments)
}

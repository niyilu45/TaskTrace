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
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"xorm.io/xorm"
)

func taskTraceHideForUndo(t *testing.T, s *xorm.Session, member *taskTraceSyncPeer, taskID int64) string {
	t.Helper()
	task := &Task{ID: taskID}
	allowed, err := task.CanDelete(s, member.actor)
	require.NoError(t, err)
	require.True(t, allowed)
	before, supported, err := captureTaskTraceUndo(s, member.actor, "delete", task)
	require.NoError(t, err)
	require.True(t, supported)
	require.NoError(t, task.Delete(s, member.actor))
	undo, _, _, changed, err := finishTaskTraceUndo(s, member.actor, "delete", task, before)
	require.NoError(t, err)
	require.True(t, changed)
	return undo
}

func TestTaskTraceLocalViewUndoChecksLiveAccess(t *testing.T) {
	peers := taskTraceLifecyclePeers(t)
	owner, member := peers[0], peers[1]
	child := member.binding.NodeTasks["child"]
	const body = "<p>Not published yet</p>"
	var undo string
	member.edit(t, func(s *xorm.Session) {
		require.NoError(t, (&TaskComment{TaskID: child, Comment: body}).Create(s, member.actor))
		undo = taskTraceHideForUndo(t, s, member, child)
	})

	path := filepath.Join(taskTraceTeamShareDir(owner.binding.Repository, owner.binding.ShareID), "manifest.json")
	var manifest TaskTraceTeamManifest
	require.NoError(t, taskTraceTeamReadManifest(path, &manifest))
	assertDenied := func() {
		t.Helper()
		require.NoError(t, taskTraceTeamWriteManifest(path, &manifest))
		member.edit(t, func(s *xorm.Session) {
			_, err := restoreTaskTraceUndo(s, member.actor, undo)
			require.ErrorAs(t, err, &ErrGenericForbidden{})
			_, _, err = (&Task{ID: child}).CanRead(s, member.actor)
			require.True(t, IsErrTaskDoesNotExist(err))
			var notes []TaskComment
			require.NoError(t, s.Where("task_id = ?", child).Find(&notes))
			require.Len(t, notes, 1)
			require.Contains(t, notes[0].Comment, body)
		})
	}
	grants := manifest.Permissions["child"]
	manifest.Permissions["child"] = []TaskTraceTeamMemberPermission{{Username: owner.actor.Username, Read: true, Write: true, Owner: true}, {Username: member.actor.Username}}
	assertDenied()
	manifest.Permissions["child"] = grants
	members := manifest.Members
	manifest.Members = []string{owner.actor.Username}
	assertDenied()
	manifest.Members = members
	require.NoError(t, taskTraceTeamWriteManifest(path, &manifest))
	member.edit(t, func(s *xorm.Session) {
		_, err := restoreTaskTraceUndo(s, member.actor, undo)
		require.NoError(t, err)
	})
	member.sync(t)
	owner.sync(t)
	owner.edit(t, func(s *xorm.Session) {
		var notes []TaskComment
		require.NoError(t, s.Where("task_id = ?", owner.binding.NodeTasks["child"]).Find(&notes))
		require.Len(t, notes, 1)
		require.Contains(t, notes[0].Comment, body)
	})
}

func TestTaskTraceLocalViewUndoFiltersRevokedItem(t *testing.T) {
	t.Run("undo", func(t *testing.T) { taskTraceCheckRevokedItem(t, false) })
	t.Run("reimport", func(t *testing.T) { taskTraceCheckRevokedItem(t, true) })
}

func taskTraceCheckRevokedItem(t *testing.T, reimport bool) {
	t.Helper()
	peers := taskTraceLifecyclePeers(t)
	owner, member := peers[0], peers[1]
	owner.edit(t, func(s *xorm.Session) {
		id := owner.binding.NodeTasks["child"]
		image := &TaskAttachment{TaskID: id}
		data := []byte("restricted local view image")
		require.NoError(t, image.NewAttachment(s, bytes.NewReader(data), "private.png", uint64(len(data)), owner.actor))
		owner.list(t, s, "child", func(items map[string]string) {
			items["public"] = "<p>Visible item</p>"
			items["private"] = fmt.Sprintf("<p>Restricted item</p><img src=\"/api/v1/tasks/%d/attachments/%d\">", id, image.ID)
		})
	})
	owner.sync(t)
	member.sync(t)
	assertVisible := func(s *xorm.Session, peer *taskTraceSyncPeer, private bool) {
		t.Helper()
		id := peer.binding.NodeTasks["child"]
		task, err := GetTaskByIDSimple(s, id)
		require.NoError(t, err)
		require.Zero(t, task.TaskTraceHiddenBy)
		list, err := taskTraceReadOutstanding(s, id)
		require.NoError(t, err)
		require.Contains(t, list.original, "Visible item")
		var comments []TaskComment
		require.NoError(t, s.Where("task_id = ?", id).Find(&comments))
		files, err := getTaskAttachmentsByTaskIDs(s, []int64{id})
		require.NoError(t, err)
		if private {
			require.Contains(t, list.original, "Restricted item")
			require.Len(t, files, 1)
			require.Len(t, comments, 3, "checklist and both original activities")
		} else {
			require.NotContains(t, list.original, "Restricted item")
			for _, comment := range comments {
				require.NotContains(t, comment.Comment, "Restricted item")
			}
			require.Len(t, comments, 2, "checklist and the visible activity")
			require.Empty(t, files)
		}
	}
	var undo string
	member.edit(t, func(s *xorm.Session) {
		assertVisible(s, member, true)
		undo = taskTraceHideForUndo(t, s, member, member.binding.NodeTasks["child"])
	})
	member.sync(t)
	path := filepath.Join(taskTraceTeamShareDir(owner.binding.Repository, owner.binding.ShareID), "manifest.json")
	var manifest TaskTraceTeamManifest
	require.NoError(t, taskTraceTeamReadManifest(path, &manifest))
	manifest.Permissions[taskTraceTeamPermissionKey("child", "private")] = []TaskTraceTeamMemberPermission{
		{Username: owner.actor.Username, Read: true, Write: true, Owner: true},
		{Username: member.actor.Username},
	}
	require.NoError(t, taskTraceTeamWriteManifest(path, &manifest))
	member.edit(t, func(s *xorm.Session) {
		task, err := GetTaskByIDSimple(s, member.binding.NodeTasks["child"])
		require.NoError(t, err)
		require.True(t, task.TaskTraceViewPruned)
		if reimport {
			link := taskTraceTeamEncodeLinkPaths(member.binding.Repository, nil, member.binding.ShareID, member.binding.Secret)
			_, err = TaskTraceTeamImport(s, member.actor, TaskTraceTeamImportRequest{Link: link, ProjectID: member.binding.ProjectID})
		} else {
			_, err = restoreTaskTraceUndo(s, member.actor, undo)
		}
		require.NoError(t, err)
		assertVisible(s, member, false)
	})
	member.sync(t)
	owner.sync(t)
	member.edit(t, func(s *xorm.Session) { assertVisible(s, member, false) })
	owner.edit(t, func(s *xorm.Session) { assertVisible(s, owner, true) })
}

func TestTaskTraceLocalViewUndoRestoresOnlyReadableDescendants(t *testing.T) {
	peers := taskTraceLifecyclePeers(t)
	owner, member := peers[0], peers[1]
	root, child := member.binding.RootTaskID, member.binding.NodeTasks["child"]
	var undo string
	member.edit(t, func(s *xorm.Session) {
		undo = taskTraceHideForUndo(t, s, member, root)
	})
	member.sync(t)
	path := filepath.Join(taskTraceTeamShareDir(owner.binding.Repository, owner.binding.ShareID), "manifest.json")
	var manifest TaskTraceTeamManifest
	require.NoError(t, taskTraceTeamReadManifest(path, &manifest))
	grants := manifest.Permissions["child"]
	manifest.Permissions["child"] = []TaskTraceTeamMemberPermission{
		{Username: owner.actor.Username, Owner: true, Read: true, Write: true},
		{Username: member.actor.Username},
	}
	require.NoError(t, taskTraceTeamWriteManifest(path, &manifest))
	member.edit(t, func(s *xorm.Session) {
		_, err := restoreTaskTraceUndo(s, member.actor, undo)
		require.NoError(t, err)
		restored, err := GetTaskByIDSimple(s, root)
		require.NoError(t, err)
		require.Zero(t, restored.TaskTraceHiddenBy)
		require.Equal(t, "Root", restored.Title)
		hidden, err := GetTaskByIDSimple(s, child)
		require.NoError(t, err)
		require.Equal(t, root, hidden.TaskTraceHiddenBy)
		require.True(t, hidden.TaskTraceViewPruned)
		require.Empty(t, hidden.Title)
	})
	manifest.Permissions["child"] = grants
	require.NoError(t, taskTraceTeamWriteManifest(path, &manifest))
	member.edit(t, func(s *xorm.Session) {
		link := taskTraceTeamEncodeLinkPaths(member.binding.Repository, nil, member.binding.ShareID, member.binding.Secret)
		_, err := TaskTraceTeamImport(s, member.actor, TaskTraceTeamImportRequest{Link: link, ProjectID: member.binding.ProjectID})
		require.NoError(t, err)
		restored, err := GetTaskByIDSimple(s, child)
		require.NoError(t, err)
		require.Zero(t, restored.TaskTraceHiddenBy)
		require.Equal(t, "Child", restored.Title)
	})
}

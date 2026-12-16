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
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/require"
	"xorm.io/xorm"
)

func taskTraceEditedProgressBody() string {
	// Match DailyProgressMemberEditor: the revision is still user2's daily
	// progress even though user1 is the person who submitted the edit.
	const marker = `{"id":"correction","author":"user2","editor":"ORG\\user1"}`
	const body = `<h3 data-tasktrace-team-merged="first">每日进展 · 2026-12-16</h3><p>Correction</p>` //nolint:gosmopolitan
	return body + "<!--tasktrace-team:" + base64.RawURLEncoding.EncodeToString([]byte(marker)) + "-->"
}

func TestTaskTraceTeamProgressNotificationUsesEditorOnly(t *testing.T) {
	previous := TaskTraceTeamSnapshot{Tasks: []TaskTraceTeamTask{{NodeID: "root"}}}
	comment := TaskTraceTeamComment{ID: "correction", Author: "user2", Body: taskTraceEditedProgressBody()}
	current := TaskTraceTeamSnapshot{Tasks: []TaskTraceTeamTask{{NodeID: "root", Comments: []TaskTraceTeamComment{comment}}}}
	changes := taskTraceTeamProgressChanges(&previous, current, "USER1")
	require.Len(t, changes, 1)
	change := &changes[0]
	require.Equal(t, comment, change.Comment)
	for _, passive := range []string{"user2", "user3"} {
		require.Nil(t, taskTraceTeamProgressChanges(&previous, current, passive))
	}
	require.Nil(t, taskTraceTeamProgressChanges(&current, current, "user1"))
}

func TestTaskTraceTeamProgressNotificationSyncEditor(t *testing.T) {
	peers := taskTraceLifecyclePeers(t)
	owner, member := peers[0], peers[1]
	member.edit(t, func(s *xorm.Session) {
		body := taskTraceTeamAddMarker("<h3>每日进展 · 2026-12-16</h3><p>First</p>", "first", "user2") //nolint:gosmopolitan
		require.NoError(t, (&TaskComment{TaskID: member.binding.RootTaskID, Comment: body}).Create(s, member.actor))
	})
	member.sync(t)
	owner.sync(t)
	for _, peer := range peers {
		peer.activate(t)
		state, err := taskTraceTeamLoadState()
		require.NoError(t, err)
		state.Bindings[0].Notify = true
		require.NoError(t, taskTraceTeamSaveState(state))
	}
	owner.edit(t, func(s *xorm.Session) {
		require.NoError(t, (&TaskComment{TaskID: owner.binding.RootTaskID, Comment: taskTraceEditedProgressBody()}).Create(s, owner.actor))
	})
	for range 3 {
		owner.sync(t)
		member.sync(t)
	}
	owner.edit(t, func(s *xorm.Session) {
		require.Empty(t, taskTraceTeamNotifications(s, &owner.binding, owner.actor.Username))
	})
	member.edit(t, func(s *xorm.Session) {
		notifications := taskTraceTeamNotifications(s, &member.binding, member.actor.Username)
		require.Len(t, notifications, 1)
		notice := notifications[0]
		require.Equal(t, owner.actor.Username, notice.Actor)
		require.Equal(t, "correction", notice.SharedCommentID)
		require.Equal(t, member.binding.RootTaskID, notice.TaskID)
		require.Positive(t, notice.CommentID)
		comment := &TaskComment{ID: notice.CommentID, TaskID: notice.TaskID}
		require.NoError(t, comment.ReadOne(s, member.actor))
		marker, ok := taskTraceTeamReadMarker(comment.Comment)
		require.True(t, ok)
		require.Equal(t, member.actor.Username, marker.Author)
		require.Equal(t, `ORG\user1`, marker.Editor)
	})
}

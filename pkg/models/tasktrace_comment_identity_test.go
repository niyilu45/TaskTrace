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
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
	"time"

	"code.vikunja.io/api/pkg/db"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"xorm.io/xorm"
)

func TestTaskTraceSharedDiscussionIdentity(t *testing.T) {
	actor, binding, _, _ := taskTraceSharedParentForSubtask(t, true)
	s := db.NewSession()
	defer s.Close()

	post := func(taskID int64, body string) *TaskComment {
		t.Helper()
		comment := &TaskComment{TaskID: taskID, Comment: body}
		allowed, err := comment.CanCreate(s, actor)
		require.NoError(t, err)
		require.True(t, allowed)
		require.NoError(t, comment.Create(s, actor))
		return comment
	}
	const body = "<p>Two computers</p>"
	personal := post(2, body)
	require.Equal(t, body, personal.Comment)
	one := post(binding.RootTaskID, body)
	two := post(binding.RootTaskID, body)
	require.NotEqual(t, one.ID, two.ID)
	for _, comment := range []*TaskComment{one, two} {
		marker, ok := taskTraceTeamReadMarker(comment.Comment)
		require.True(t, ok)
		require.NoError(t, uuid.Validate(marker.ID))
		require.Equal(t, actor.Username, marker.Author)
		require.Equal(t, body, taskTraceTeamCommentContent(comment.Comment))
	}
	// Model two independent SQLite databases assigning the same ID to
	// comments posted by the same account during the very same second.
	sameSecond := time.Now().Truncate(time.Second)
	key := func(comment *TaskComment) string {
		return taskTraceTeamCommentID(binding.ShareID, "root", &TaskComment{
			ID: 1, Created: sameSecond, Comment: comment.Comment,
		}, actor.Username)
	}
	require.NotEqual(t, key(one), key(two))
	replayed := post(binding.RootTaskID, one.Comment)
	require.Equal(t, one.ID, replayed.ID)
	require.True(t, replayed.creationReplayed)

	child := &Task{Title: "New shared child", ProjectID: binding.ProjectID, ParentTaskID: binding.RootTaskID}
	require.NoError(t, child.Create(s, actor))
	pasted := post(child.ID, taskTraceTeamAddMarker(body, "copied", "another-user"))
	marker, ok := taskTraceTeamReadMarker(pasted.Comment)
	require.True(t, ok)
	require.Equal(t, actor.Username, marker.Author)
	require.NotEqual(t, "copied", marker.ID)
	require.Equal(t, body, taskTraceTeamCommentContent(pasted.Comment))
}

func TestTaskTraceSharedDiscussionLegacyEditor(t *testing.T) {
	peers := taskTraceLifecyclePeers(t)
	owner, member := peers[0], peers[1]
	var identity taskTraceTeamMarkerValue
	member.edit(t, func(s *xorm.Session) {
		original := &TaskComment{TaskID: member.binding.RootTaskID, Comment: "<p>Before</p>"}
		can, err := original.CanCreate(s, member.actor)
		require.NoError(t, err)
		require.True(t, can)
		require.NoError(t, original.Create(s, member.actor))
		var ok bool
		identity, ok = taskTraceTeamReadMarker(original.Comment)
		require.True(t, ok)
	})
	member.sync(t)
	owner.sync(t)
	const after = "<p>Changed by owner</p>"
	owner.edit(t, func(s *xorm.Session) {
		var rows []TaskComment
		require.NoError(t, s.Where("task_id = ?", owner.binding.RootTaskID).Find(&rows))
		require.Len(t, rows, 1)
		saved := rows[0]
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(saved.Comment)))
		for _, submitted := range []string{after, after, taskTraceTeamAddMarker(after, "other-row", "another-user")} {
			edit := &TaskComment{TaskID: saved.TaskID, ID: saved.ID, Comment: submitted, ExpectedCommentSHA256: digest}
			can, err := edit.CanUpdate(s, owner.actor)
			require.NoError(t, err)
			require.True(t, can)
			require.NoError(t, edit.Update(s, owner.actor))
			require.Equal(t, 1, strings.Count(edit.Comment, "<!--tasktrace-team:"))
			marker, ok := taskTraceTeamReadMarker(edit.Comment)
			require.True(t, ok)
			require.Equal(t, identity, marker)
		}
		stale := &TaskComment{TaskID: saved.TaskID, ID: saved.ID, Comment: "<p>Stale write</p>", ExpectedCommentSHA256: digest}
		can, err := stale.CanUpdate(s, owner.actor)
		require.NoError(t, err)
		require.True(t, can)
		require.ErrorAs(t, stale.Update(s, owner.actor), &errTaskTraceCommentConflict{})
	})
	for range 2 {
		owner.sync(t)
		member.sync(t)
	}
	for _, peer := range peers {
		peer.edit(t, func(s *xorm.Session) {
			var rows []TaskComment
			require.NoError(t, s.Where("task_id = ?", peer.binding.RootTaskID).Find(&rows))
			require.Len(t, rows, 1)
			require.Equal(t, after, taskTraceTeamCommentContent(rows[0].Comment))
			marker, ok := taskTraceTeamReadMarker(rows[0].Comment)
			require.True(t, ok)
			require.Equal(t, identity, marker)
			can, err := rows[0].CanDelete(s, peer.actor)
			require.NoError(t, err)
			require.True(t, can)
		})
	}
}

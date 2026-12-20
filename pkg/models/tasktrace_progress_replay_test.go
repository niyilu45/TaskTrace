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
	"strings"
	"testing"
	"time"

	"code.vikunja.io/api/pkg/db"
	"github.com/stretchr/testify/require"
)

func TestTaskTraceSharedProgressReplay(t *testing.T) {
	actor, binding, _, _ := taskTraceSharedParentForSubtask(t, true)
	s := db.NewSession()
	defer s.Close()

	importNote := func(id, author, parents string, clock int64) *TaskComment {
		t.Helper()
		row := taskTraceBranchExportNote(0, id, author, parents, "<p>"+id+"</p>", time.Unix(clock, 0))
		row.TaskID = binding.RootTaskID
		require.NoError(t, row.CreateWithTimestamps(s, actor))
		return row
	}
	post := func(body, digest string) (*TaskComment, error) {
		t.Helper()
		row := &TaskComment{
			TaskID:                binding.RootTaskID,
			Comment:               body,
			ExpectedCommentSHA256: digest,
		}
		allowed, err := row.CanCreate(s, actor)
		require.NoError(t, err)
		require.True(t, allowed)
		return row, row.Create(s, actor)
	}
	receipt := func(saved *TaskComment, digest string) {
		t.Helper()
		row, err := post(saved.Comment, digest)
		require.NoError(t, err)
		require.True(t, row.creationReplayed)
		require.Equal(t, saved.ID, row.ID)
		require.Equal(t, saved.Comment, row.Comment)
	}
	conflict := func(body, digest string) {
		t.Helper()
		row, err := post(body, digest)
		require.ErrorIs(t, err, errTaskTraceCommentConflict{})
		require.False(t, row.creationReplayed)
	}

	// Import order and a different author's parent IDs cannot determine
	// whether a revision is still part of the day.
	first := importNote("first", "user2", "", 200)
	legacy := importNote("legacy", "user2", "", 100)
	other := importNote("other", actor.Username, "first", 300)
	receipt(first, "")
	conflict(legacy.Comment, "")

	base := taskTraceTeamVersion(first.Comment)
	edit, err := post(taskTraceEditedProgressBody(), base)
	require.NoError(t, err)
	receipt(edit, base)
	conflict(first.Comment, taskTraceTeamVersion(""))
	conflict(first.Comment, "")
	conflict(strings.Replace(edit.Comment, "Correction", "Changed", 1), base)
	conflict(taskTraceTeamAddMarker(taskTraceTeamCommentContent(edit.Comment), "correction", "user2"), base)

	// The older sibling contributes until a later save incorporates both.
	parallel := importNote("parallel", "USER2@example.com", "first", 150)
	receipt(parallel, base)
	receipt(edit, base)
	conflict(legacy.Comment, "")
	joined := importNote("joined", "user2", "first,parallel,correction", 120)
	conflict(parallel.Comment, base)
	conflict(edit.Comment, base)
	receipt(joined, base)
	receipt(other, "")

	// Even a legacy marker without an author must respect a synced archive.
	anonymous := importNote("anonymous", "", "", 500)
	require.NoError(t, taskTraceMergeProgressArchive(s, binding.RootTaskID, taskTraceProgressArchive{
		taskTraceArchiveCause("removed"): {
			taskTraceArchiveParent("2026-12-16", "", "anonymous"),
		},
	}, nil))
	conflict(anonymous.Comment, "")
	require.NoError(t, s.Rollback())
}

func TestTaskTraceDeletedProgressReplay(t *testing.T) {
	actor, binding, _, _ := taskTraceSharedParentForSubtask(t, true)
	taskID := binding.RootTaskID
	s := db.NewSession()
	defer s.Close()
	old := TaskTraceTeamComment{
		ID:      "removed",
		Deleted: true,
	}
	events := []TaskTraceTeamComment{
		old,
		{ID: "still-live"},
		old,
	}
	for range 2 {
		require.NoError(t, taskTraceMergeProgressArchive(s, taskID, nil, events))
	}
	body := "<h3>每日进展 · 2026-12-16</h3><p>Repeated text</p>" //nolint:gosmopolitan // Persisted heading.
	request := func(task int64, key string) (*TaskComment, error) {
		t.Helper()
		row := &TaskComment{
			TaskID:                task,
			Comment:               taskTraceTeamAddMarker(body, key, actor.Username),
			ExpectedCommentSHA256: taskTraceTeamVersion(""),
		}
		ok, err := row.CanCreate(s, actor)
		require.NoError(t, err)
		require.True(t, ok)
		return row, row.Create(s, actor)
	}
	_, err := request(taskID, old.ID)
	require.ErrorIs(t, err, errTaskTraceCommentConflict{})
	_, err = request(2, old.ID)
	require.NoError(t, err, "another task can use the same ID")
	require.NoError(t, taskTraceCheckProgressReplay(s, taskID, "still-live"))
	require.NoError(t, taskTraceCheckProgressReplay(s, taskID, "new-save"))

	// Importing an authorized restore is not a new POST. Once present it
	// provides a live receipt, even after this client saw the deletion.
	restored := &TaskComment{
		TaskID:  taskID,
		Comment: taskTraceTeamAddMarker(body, old.ID, actor.Username),
	}
	require.NoError(t, restored.CreateWithTimestamps(s, actor))
	replayed, err := request(taskID, old.ID)
	require.NoError(t, err)
	require.True(t, replayed.creationReplayed)
	require.Equal(t, restored.ID, replayed.ID)
	require.NoError(t, s.Rollback())
	read := db.NewSession()
	defer read.Close()
	require.NoError(t, taskTraceCheckProgressReplay(read, taskID, old.ID), "a rolled back sync must not retire an ID")
}

func TestTaskTraceUndoProgressReplay(t *testing.T) {
	actor, binding, _, _ := taskTraceSharedParentForSubtask(t, true)
	taskID := binding.RootTaskID
	s := db.NewSession()
	defer s.Close()
	day := "每日进展 · 2026-12-16" //nolint:gosmopolitan // Persisted heading.
	initial := taskTraceTeamAddMarker("<h3>"+day+"</h3><p>A</p>", "initial", actor.Username)
	next := taskTraceTeamAddMarker("<h3 data-tasktrace-team-merged=\"initial\">"+day+"</h3><p>B</p>", "next", actor.Username)
	base := &TaskComment{
		TaskID:  taskID,
		Comment: initial,
	}
	require.NoError(t, base.CreateWithTimestamps(s, actor))
	require.NoError(t, taskTraceRecordProgressRemoval(s, taskID, next, false))
	require.ErrorIs(t, taskTraceCheckProgressReplay(s, taskID, "next"), errTaskTraceCommentConflict{})
	require.NoError(t, taskTraceMarkArchivedProgress(s, []*TaskComment{base}))
	require.False(t, base.ProgressArchived, "undo must reveal the preceding revision")
	require.NoError(t, taskTraceRecordProgressRemoval(s, 2, initial, true))
	require.NoError(t, taskTraceCheckProgressReplay(s, 2, "initial"))
	require.NoError(t, taskTraceRecordProgressRemoval(s, taskID, initial, true))
	require.ErrorIs(t, taskTraceCheckProgressReplay(s, taskID, "initial"), errTaskTraceCommentConflict{})
	require.NoError(t, s.Rollback())
}

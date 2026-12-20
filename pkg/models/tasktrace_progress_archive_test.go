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
	"testing"

	"code.vikunja.io/api/pkg/db"
	"github.com/stretchr/testify/require"
)

func archiveTestRevision(taskID int64) func(id, parents, date, author string) *TaskComment {
	return func(id, parents, date, author string) *TaskComment {
		heading := "<h3 data-tasktrace-team-merged=\"" + parents + "\">每日进展 · " + date + "</h3>" //nolint:gosmopolitan // Persisted heading.
		return &TaskComment{
			TaskID:  taskID,
			Comment: taskTraceTeamAddMarker(heading+"<p>"+id+"</p>", id, author),
		}
	}
}

func TestTaskTraceProgressArchiveRestoredPredecessor(t *testing.T) {
	actor, binding, _, _ := taskTraceSharedParentForSubtask(t, true)
	taskID := binding.RootTaskID
	s := db.NewSession()
	defer s.Close()
	const day = "2026-12-16"
	revision := archiveTestRevision(taskID)
	base := revision("base", taskTraceEmptyDayOrigin, day, actor.Username)
	middle := revision("middle", "base", day, actor.Username)
	latest := revision("latest", "middle,unknown,"+taskTraceEmptyDayOrigin, day, actor.Username)
	require.NoError(t, base.CreateWithTimestamps(s, actor))
	// A legacy client may have only the direct parent. The missing middle
	// row already recorded the earlier base before its own deletion.
	require.NoError(t, taskTraceRecordProgressRemoval(s, taskID, middle.Comment, true))
	require.NoError(t, taskTraceRecordProgressRemoval(s, taskID, latest.Comment, true))
	require.NoError(t, middle.CreateWithTimestamps(s, actor))
	require.NoError(t, taskTraceUndoProgressArchive(s, middle))
	archives, err := taskTraceReadProgressArchives(s, taskID)
	require.NoError(t, err)
	require.Len(t, archives[taskID], 1)
	require.ElementsMatch(t, []string{
		taskTraceArchiveParent(day, actor.Username, "base"),
		taskTraceArchiveParent(day, actor.Username, "middle"),
	}, archives[taskID][taskTraceArchiveCause("latest")])

	rows := []*TaskComment{
		base,
		middle,
		revision("middle", "base", "2026-12-15", actor.Username),
		revision("middle", "base", day, "other"),
	}
	require.NoError(t, taskTraceMarkArchivedProgress(s, rows))
	require.True(t, base.ProgressArchived)
	require.True(t, middle.ProgressArchived)
	require.False(t, rows[2].ProgressArchived)
	require.False(t, rows[3].ProgressArchived)
	require.NoError(t, taskTraceUndoProgressArchive(s, latest))
	require.NoError(t, taskTraceMarkArchivedProgress(s, rows))
	require.False(t, base.ProgressArchived)
	require.False(t, middle.ProgressArchived)
	require.NoError(t, s.Rollback())
}

func TestTaskTraceProgressArchiveScope(t *testing.T) {
	actor, binding, _, _ := taskTraceSharedParentForSubtask(t, true)
	taskID := binding.RootTaskID
	s := db.NewSession()
	defer s.Close()
	const day = "2026-12-16"
	const previous = "2026-12-15"
	revision := archiveTestRevision(taskID)
	base := revision("base", taskTraceEmptyDayOrigin, day, actor.Username)
	other := revision("other", taskTraceEmptyDayOrigin, day, "user2")
	earlier := revision("earlier", taskTraceEmptyDayOrigin, previous, actor.Username)
	for _, row := range []*TaskComment{base, other, earlier} {
		require.NoError(t, row.CreateWithTimestamps(s, actor))
	}
	otherEdit := revision("other-edit", "other", day, "user2")
	earlierEdit := revision("earlier-edit", "earlier", previous, actor.Username)
	require.NoError(t, taskTraceRecordProgressRemoval(s, taskID, otherEdit.Comment, true))
	require.NoError(t, taskTraceRecordProgressRemoval(s, taskID, earlierEdit.Comment, true))

	// A remote tombstone has no date. Its archive may only contribute
	// hashes matched to this author's history on the actual day.
	remote := revision("remote", "base", day, actor.Username)
	require.NoError(t, taskTraceMergeProgressArchive(s, taskID, taskTraceProgressArchive{
		taskTraceArchiveCause("remote"): {
			taskTraceArchiveParent(day, actor.Username, "base"),
			taskTraceArchiveParent(day, "user2", "other"),
			taskTraceArchiveParent(previous, actor.Username, "earlier"),
		},
	}, []TaskTraceTeamComment{
		{
			ID:      "remote",
			Deleted: true,
		},
		{
			ID:      "other-edit",
			Deleted: true,
		},
		{
			ID:      "earlier-edit",
			Deleted: true,
		},
	}))
	last := revision("last", "other-edit,earlier-edit,remote", day, actor.Username)
	require.NoError(t, taskTraceRecordProgressRemoval(s, taskID, last.Comment, true))
	for _, restored := range []*TaskComment{otherEdit, earlierEdit, remote} {
		require.NoError(t, taskTraceUndoProgressArchive(s, restored))
	}
	archives, err := taskTraceReadProgressArchives(s, taskID)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{
		taskTraceArchiveParent(day, actor.Username, "base"),
		taskTraceArchiveParent(day, actor.Username, "remote"),
	}, archives[taskID][taskTraceArchiveCause("last")])
	require.NoError(t, taskTraceMarkArchivedProgress(s, []*TaskComment{base, other, earlier}))
	require.True(t, base.ProgressArchived)
	require.False(t, other.ProgressArchived)
	require.False(t, earlier.ProgressArchived)
	require.NoError(t, s.Rollback())
}

func TestTaskTraceProgressUndoDependentSuccessor(t *testing.T) {
	rev := func(id string, parents ...string) taskTraceRevision {
		return taskTraceRevision{
			row:     &TaskComment{},
			day:     "2026-12-16",
			author:  "alice",
			id:      id,
			parents: parents,
		}
	}
	current := rev("middle", "base", taskTraceEmptyDayOrigin)
	index := taskTraceRevisionIndex{"base": rev("base")}
	require.NoError(t, index.checkProgressUndo(current), "latest revision is safe to undo")
	index["last"] = rev("last", "middle")
	var conflict ErrTaskTraceUndoConflict
	require.ErrorAs(t, index.checkProgressUndo(current), &conflict)
	index["last"] = rev("last", "base", "middle")
	require.NoError(t, index.checkProgressUndo(current), "modern successor already absorbed base")
	index["other"] = rev("other", "base")
	index["last"] = rev("last", "middle", "other")
	require.NoError(t, index.checkProgressUndo(current), "alternate ancestry still covers base")
}

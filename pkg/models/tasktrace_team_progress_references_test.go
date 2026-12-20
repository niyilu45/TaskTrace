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

	"github.com/stretchr/testify/require"
)

func TestTaskTraceMergeDifferentLocalQuoteNumbers(t *testing.T) {
	q := taskTraceProgressQuote{key: "r" + strings.Repeat("a", 32), day: "2026-12-16"}
	extra := taskTraceProgressQuote{key: "r" + strings.Repeat("b", 32), day: "2026-12-16"}
	quote := func(ref taskTraceProgressQuote, id, text string) string {
		return ref.header(id, id, id) + "<p>" + text + "</p></div></blockquote>"
	}
	base := TaskTraceTeamComment{ID: "shared", Author: "alice", Body: "<p>A</p><p>B</p>" + quote(q, "8", "shared quote")}
	edit := func(device, body string) TaskTraceTeamComment {
		return TaskTraceTeamComment{ID: base.ID, Author: base.Author, Body: body, Edits: taskTraceDiscussionEdits{device: 1}, References: taskTraceReferenceTargets{q.identity(): {"original"}}}
	}
	left := edit("l", "<p>L</p><p>B</p>"+quote(q, "6", "shared quote")+quote(extra, "7", "extra quote"))
	left.References[extra.identity()] = []string{"second"}
	right := edit("r", "<p>A</p><p>R</p>"+quote(q, "9", "shared quote"))
	for _, heads := range []taskTraceDiscussionHeads{{left, right}, {right, left}} {
		merged := heads.merge(right, base)
		require.Equal(t, 1, strings.Count(merged.Body, "shared quote"))
		require.Equal(t, 1, strings.Count(merged.Body, "extra quote"))
		require.Contains(t, merged.Body, "<p>L</p><p>R</p>")
		require.Equal(t, left.References, merged.References)
		require.Len(t, right.References, 1)
		local := map[string]*TaskComment{
			"original": taskTraceBranchExportNote(14, "original", "alice", "", "", merged.Created),
			"second":   taskTraceBranchExportNote(18, "second", "alice", "", "", merged.Created),
		}
		local["original"].TaskID, local["second"].TaskID = 19, 19
		body := merged.References.localBody(merged.Body, 19, local)
		require.Contains(t, body, "/tasks/19#comment-14")
		require.Contains(t, body, "/tasks/19#comment-18")
		require.Equal(t, body, merged.References.localBody(body, 19, local))
	}

	// Even if the stale local numbering would sort last, prefer the copy
	// whose author could identify the source on this task and day.
	stale := right
	stale.References = taskTraceReferenceTargets{q.identity(): {}}
	require.True(t, taskTraceTeamCommentEventSupersedes(right, stale))
	require.False(t, taskTraceTeamCommentEventSupersedes(stale, right))
}

func TestTaskTraceInheritReferenceTargets(t *testing.T) {
	q := taskTraceProgressQuote{
		key: "r" + strings.Repeat("a", 32),
		day: "2026-12-15",
	}
	revision := func(id, author, parent string, targets ...string) TaskTraceTeamComment {
		row := TaskTraceTeamComment{
			ID:         id,
			Author:     author,
			References: taskTraceReferenceTargets{q.identity(): targets},
		}
		body := q.header("8", "", "") + "<p>snapshot</p></div></blockquote>"
		row.Body = taskTraceBranchExportNote(1, id, author, parent, body, row.Created).Comment
		return row
	}
	events := []TaskTraceTeamComment{
		revision("latest", "alice", "edit"),
		revision("edit", "ALICE", "base", "a"),
		revision("base", "alice", "", "a", "b"),
		revision("other-author", "bob", "base"),
		revision("other-day", "alice", "base"),
		revision("other-source", "alice", "base", "unrelated"),
		revision("independent", "alice", ""),
		revision("unquoted", "alice", "base"),
		revision("after-removal", "alice", "unquoted"),
	}
	events[4].Body = strings.Replace(events[4].Body, "2026-12-16", "2026-12-17", 1)
	events[7].References = nil
	original := events[1].References
	taskTraceInheritReferenceTargets(events)
	require.Equal(t, []string{"a"}, original[q.identity()])
	for _, i := range []int{0, 1} {
		require.Equal(t, events[2].References, events[i].References)
	}
	for _, i := range []int{3, 4, 6, 7, 8} {
		require.Empty(t, events[i].References[q.identity()], events[i].ID)
	}
	require.Equal(t, []string{"unrelated"}, events[5].References[q.identity()])
}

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

	"github.com/stretchr/testify/require"
)

//nolint:gosmopolitan // Wire format of a daily progress entry.
func taskTraceBranchExportNote(id int64, stable, author, parents, text string, created time.Time) *TaskComment {
	body := `<h3 data-tasktrace-team-merged="` + parents + `">每日进展 · 2026-12-16</h3>` + text
	return &TaskComment{ID: id, Created: created, Updated: created, Comment: taskTraceTeamAddMarker(body, stable, author)}
}

func TestTaskTraceMarkdownSharedProgressBranches(t *testing.T) {
	now := time.Date(2026, 12, 16, 13, 0, 0, 0, time.UTC)
	base := taskTraceBranchExportNote(1, "base", "user2", "", "<p>old draft</p>", now.Add(-time.Hour))
	report := &TaskTracePeriodReview{From: now.Add(-2 * time.Hour), Until: now.Add(time.Hour)}
	for _, reverse := range []bool{false, true} {
		early, late := int64(2), int64(3)
		if reverse {
			early, late = late, early
		}
		left := taskTraceBranchExportNote(early, "Z", `DOMAIN\user2`, "base", "<p>start</p><p>left</p><p>end</p>", now)
		right := taskTraceBranchExportNote(late, "a", "USER2", "base", "<p>start</p><p>right</p><p>end</p>", now)
		history := []*TaskComment{right, left, base}
		if reverse {
			history[0], history[1] = history[1], history[0]
		}
		// Pasted older comments can carry a copy of a progress marker.
		history = append(history, &TaskComment{ID: 9, Created: now, Comment: taskTraceTeamAddMarker("<p>ordinary</p>", "a", "user2")})
		days := taskTraceMarkdownDaily(history)
		require.Len(t, days, 1)
		require.Equal(t, right.ID, days[0].id)
		require.Equal(t, "<p>start</p><p>left</p><p>right</p><p>end</p>", days[0].body)
		entries, err := report.collectEntries(history, func(body string) (string, error) { return body, nil })
		require.NoError(t, err)
		require.Len(t, entries, 1)
		require.Equal(t, days[0].body, entries[0].body)
		require.Equal(t, "USER2", entries[0].author)

		next := taskTraceBranchExportNote(4, "merged", "user2", "a,Z,base", "<p>reviewed</p>", now.Add(time.Minute))
		days = taskTraceMarkdownDaily(append([]*TaskComment{next}, history...))
		require.Len(t, days, 1)
		require.Equal(t, next.ID, days[0].id)
		require.NotContains(t, days[0].body, "left")
	}
}

func TestTaskTraceMarkdownRevisionImagesAndReferences(t *testing.T) {
	stamp := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	const image = `<img src="/api/v2/tasks/1/attachments/7"/>`
	const quote = `<blockquote data-tasktrace-reference="1" data-reference-id="r0123456789abcdef0123456789abcdef"><p>quoted</p><div data-tasktrace-reference-content="1"><img src="/api/v2/tasks/1/attachments/8"/></div></blockquote>`
	first := "<p>repeat</p><p>repeat</p>" + image + quote
	history := []*TaskComment{
		taskTraceBranchExportNote(2, "b", "alice", "absent", first, stamp),
		taskTraceBranchExportNote(3, "a", "alice", "absent", first, stamp),
		taskTraceBranchExportNote(4, "0", "alice", "absent", "<p>second</p>"+strings.Replace(image, "/v2/", "/v1/", 1)+quote, stamp.Add(time.Millisecond)),
	}
	days := taskTraceMarkdownDaily(history)
	require.Len(t, days, 1)
	require.Equal(t, int64(4), days[0].id)
	body := days[0].body
	require.Equal(t, 2, strings.Count(body, "repeat"))
	require.Equal(t, 1, strings.Count(body, "quoted"))
	require.Equal(t, 1, strings.Count(body, "/attachments/7"))
	require.Equal(t, 1, strings.Count(body, "/attachments/8"))
	require.NotContains(t, body, "tasktrace-team:")
	require.Less(t, strings.Index(body, "repeat"), strings.Index(body, "second"))
}

func TestTaskTraceMarkdownLegacyVersionsAndIndependentAuthors(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	history := []*TaskComment{
		taskTraceBranchExportNote(7, "new", "user1", "", "<p>current</p>", now),
		taskTraceBranchExportNote(4, "old", "user1", "", "<p>prior</p>", now),
		taskTraceBranchExportNote(3, "b", "user2", "old", "<p>other</p>", now),
		taskTraceBranchExportNote(2, "a", "user2", "old", "<p>other prior</p>", now),
	}
	days := taskTraceMarkdownDaily(history)
	require.Len(t, days, 2)
	require.Equal(t, "new", days[0].key)
	require.Equal(t, "b", days[1].key)
	require.NotContains(t, days[1].body, "other prior")
}

func TestTaskTraceDailyEditsAgainstCommonVersion(t *testing.T) {
	now := time.Date(2026, 12, 16, 13, 0, 0, 0, time.UTC)
	const original = "<p>A</p><p>same</p><p>B</p><p>C</p>"
	for _, tc := range []struct {
		name    string
		changes []string
		want    string
	}{
		{"two sides and middle", []string{"<p>1</p><p>same</p><p>B</p><p>3</p>", "<p>A</p><p>same</p><p>2</p><p>C</p>"}, "<p>1</p><p>same</p><p>2</p><p>3</p>"},
		{"multiple insertions", []string{"<p>added</p>" + original + "<p>last</p>", "<p>A</p><p>same</p><p>2</p><p>C</p>"}, "<p>added</p><p>A</p><p>same</p><p>2</p><p>C</p><p>last</p>"},
		{"disjoint", []string{"<p>1</p><p>same</p><p>B</p><p>C</p>", "<p>A</p><p>same</p><p>B</p><p>3</p>", "<p>A</p><p>same</p><p>2</p><p>C</p>"}, "<p>1</p><p>same</p><p>2</p><p>3</p>"},
		{"competing", []string{"<p>left</p><p>same</p><p>B</p><p>C</p>", "<p>A</p><p>same</p><p>B</p><p>3</p>", "<p>right</p><p>same</p><p>B</p><p>C</p>"}, "<p>left</p><p>right</p><p>same</p><p>B</p><p>3</p>"},
		{"delete and insert", []string{"<p>same</p><p>B</p><p>C</p>", original + "<p>addition</p>"}, "<p>same</p><p>B</p><p>C</p><p>addition</p>"},
		{"concurrent inserts", []string{"<p>one</p>" + original, "<p>two</p>" + original, original}, "<p>one</p><p>two</p>" + original},
		{"deleted reference", []string{original, "<p>replacement</p>"}, "<p>replacement</p>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			earlier := taskTraceBranchExportNote(1, "earlier", "alice", "tasktrace-empty-day-v1", "<p>obsolete</p>", now.Add(time.Minute))
			base := taskTraceBranchExportNote(2, "base", "alice", "earlier", original+`<blockquote data-tasktrace-reference="1" data-reference-id="r0123456789abcdef0123456789abcdef"><p>quote</p></blockquote>`, now.Add(-time.Minute))
			history := []*TaskComment{earlier, base}
			for i, change := range tc.changes {
				history = append(history, taskTraceBranchExportNote(9-int64(i), []string{"a", "b", "c"}[i], "alice", "base,earlier,tasktrace-empty-day-v1", change, now))
			}
			days := taskTraceMarkdownDaily(history)
			require.Len(t, days, 1)
			require.Equal(t, tc.want, days[0].body)
			report := &TaskTracePeriodReview{From: now.Add(-time.Hour), Until: now.Add(time.Hour)}
			entries, err := report.collectEntries(history, func(body string) (string, error) { return body, nil })
			require.NoError(t, err)
			require.Len(t, entries, 1)
			require.Equal(t, tc.want, entries[0].body)
		})
	}
}

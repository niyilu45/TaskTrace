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
	"slices"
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

func TestTaskTraceDailyPartialOverlaps(t *testing.T) {
	const base = "<p>A</p><p>B</p><p>C</p>"
	const both = "<p>X</p><p>Y</p><p>C</p>"
	const other = "<p>Z</p><p>B</p><p>W</p>"
	for _, tc := range []struct {
		name, first, second, want string
	}{
		{"neighbor", both, other, "<p>X</p><p>Z</p><p>Y</p><p>W</p>"},
		{"reverse", other, both, "<p>Z</p><p>X</p><p>Y</p><p>W</p>"},
		{"deletion", "<p>C</p>", other, "<p>Z</p><p>W</p>"},
		{"insertion", both, "<p>A</p><p>D</p><p>B</p><p>C</p>", "<p>X</p><p>D</p><p>Y</p><p>C</p>"},
		{"equal spans", both, "<p>Z</p><p>W</p><p>C</p>", "<p>X</p><p>Y</p><p>Z</p><p>W</p><p>C</p>"},
		{"moved", "<p>B</p><p>A</p><p>C</p>", other, "<p>B</p><p>A</p>" + other},
		{"repeated", "<p>X</p><p>X</p><p>C</p>", other, "<p>X</p><p>X</p>" + other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, taskTraceMarkdownBranchBody(base, []string{tc.first, tc.second}))
			require.Equal(t, tc.want, taskTraceCombineDiscussion(base, []string{tc.first, tc.second}))
		})
	}
	spaced := "<p>A</p>\n  <p> B  </p>\r\n<p>C</p><pre>  line\n  2</pre>"
	require.Equal(t, "<p>X</p><p> B  </p><p>Y</p><pre>  line\n  2</pre>", taskTraceMarkdownBranchBody(spaced,
		[]string{strings.Replace(spaced, "A", "X", 1), strings.Replace(spaced, "C", "Y", 1)}))
}

func TestTaskTraceDailyInlineBoundaries(t *testing.T) {
	const pic = `<img src="/api/v2/tasks/4/attachments/18"/>`
	const other = `<img src="/api/v2/tasks/4/attachments/19"/>`
	for _, test := range []struct {
		name, base, first, second, want string
	}{
		{"lines", "A<br/>B", "X<br/>B", "A<br/>Y", "X<br/>Y"},
		{"blank and escaping", "A<br/><br/>B", " X &amp; Y <br/><br/>B", "A<br/><br/>Z", " X &amp; Y <br/><br/>Z"},
		{"caption and deletion", "A" + pic, "X" + pic, "A", "X"},
		{"two sides", "A" + pic + "B", "X" + pic + "B", "A" + pic + "Y", "X" + pic + "Y"},
		{"append photo", "A" + pic, "X" + pic, "A" + pic + other, "X" + pic + other},
		{"competing line", "A<br/>B", "X<br/>B", "Y<br/>B", ""},
		{"competing image", "A" + pic, "A" + other, "A", ""},
		{"moved line", "A<br/>B", "B<br/>A", "X<br/>B", ""},
		{"moved photo", pic + other + "A", other + "A" + pic, pic + other + "X", ""},
		{"append", "A<br/>B", "X<br/>B", "A<br/>B<br/>C", "X<br/>B<br/>C"},
		{"insert", "A<br/>B", "A<br/>X<br/>B", "A<br/>Y", "A<br/>X<br/>Y"},
		{"first break", "A", "A<br/>B", "X", "X<br/>B"},
		{"remove line", "A<br/>B<br/>C", "A<br/>C", "X<br/>B<br/>C", "X<br/>C"},
		{"add photo line", "A<br/>B", "A<br/>" + pic + "<br/>B", "X<br/>B", "X<br/>" + pic + "<br/>B"},
		{"insert blank", "A<br/>B", "A<br/><br/>B", "A<br/>Y", "A<br/><br/>Y"},
		{"insert and replace without anchor", "A<br/>B", "X<br/>B", "A<br/>Z<br/>Y", ""},
		{"move photo while adding line", "A" + pic + "<br/>B", "X" + pic + "<br/>B", "A<br/>B<br/>" + pic, ""},
		{"competing insertions", "A<br/>B", "A<br/>X<br/>B", "A<br/>Y<br/>B", ""},
		{"delete versus edit", "A<br/>B", "A", "A<br/>Y", ""},
		{"duplicate anchor", "A<br/>A", "A<br/>A<br/>B", "Y<br/>A", ""},
		{"formatting", "A<br/>B", "<em>X</em><br/>B", "A<br/>Y", ""},
		{"clear both", "A<br/>B", "<br/>B", "A<br/>", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := func(s string) string { return "<p>" + s + "</p>" }
			for _, pair := range [][]string{{p(test.first), p(test.second)}, {p(test.second), p(test.first)}} {
				want := p(test.want)
				if test.want == "" {
					want = pair[0] + pair[1]
				}
				require.Equal(t, taskTraceMarkdownDistinctImages(want), taskTraceMarkdownBranchBody(p(test.base), pair))
				require.Equal(t, want, taskTraceCombineDiscussion(p(test.base), pair))
			}
		})
	}
}

func TestTaskTraceDailyInlinePictures(t *testing.T) {
	const first = `<img src="/api/v2/tasks/4/attachments/18"/>`
	const second = `<img src="/api/v2/tasks/4/attachments/19"/>`
	const base = "<p>Text</p>"
	const left = "<p>" + first + "Text</p>"
	const right = "<p>Text" + second + "</p>"
	const newer = "<p>A &amp; B</p>"
	for _, order := range [][]string{{left, right, newer}, {newer, right, left}} {
		require.Equal(t, "<p>"+first+"A &amp; B"+second+"</p>", taskTraceMarkdownBranchBody(base, order))
	}
	for _, ambiguous := range []string{"<p>Other</p>", "<p>Ot" + second + "her</p>", "<p>" + second + "</p>", "<p><strong>Other</strong></p>", `<p dir="rtl">Other</p>`} {
		require.Equal(t, left+ambiguous+newer, taskTraceMarkdownBranchBody(base, []string{left, ambiguous, newer}))
	}
}

func TestTaskTraceDailyAcrossDeletedParent(t *testing.T) {
	now := time.Now().UTC()
	for _, first := range []bool{true, false} {
		created := now
		expected := "<p>detached</p><p>fresh</p>"
		if first {
			created = now.Add(-time.Minute)
			expected = "<p>fresh</p><p>detached</p>"
		}
		a := taskTraceBranchExportNote(1, "fresh", "user2", taskTraceEmptyDayOrigin, "<p>fresh</p>", created)
		b := taskTraceBranchExportNote(2, "detached", "user2", "removed", "<p>detached</p>", now)
		for _, history := range [][]*TaskComment{{a, b}, {b, a}} {
			days := taskTraceMarkdownDaily(history)
			require.Len(t, days, 1)
			require.Equal(t, expected, days[0].body)
		}
	}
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

func TestTaskTraceDailyRepeatedMergeRounds(t *testing.T) {
	now := time.Date(2026, 12, 16, 13, 0, 0, 0, time.UTC)
	note := func(id int64, key, parents, text string) *TaskComment {
		return taskTraceBranchExportNote(id, key, "alice", parents, text, now.Add(time.Duration(id)*time.Minute))
	}
	const quote = `<blockquote data-tasktrace-reference="1" data-reference-id="r0123456789abcdef0123456789abcdef"><p>obsolete</p></blockquote>`
	for _, tc := range []struct {
		name    string
		history []*TaskComment
		want    string
	}{
		{"uneven saves after a shared update", []*TaskComment{
			note(1, "base", "", "<p>A0</p><p>B0</p><p>C0</p>"),
			note(2, "s", "base", "<p>A1</p><p>B0</p><p>C0</p>"),
			note(3, "a", "s", "<p>A2</p><p>B0</p><p>C0</p>"),
			note(4, "x", "base,s,a", "<p>A3</p><p>B0</p><p>C0</p>"),
			note(5, "y", "s", "<p>A1</p><p>B1</p><p>C0</p>"),
			note(6, "offline", "base", "<p>A0</p><p>B0</p><p>C1</p>"),
		}, "<p>A3</p><p>B1</p><p>C1</p>"},
		{"two levels of lag and a genuine concurrent change", []*TaskComment{
			note(1, "base", "", "<p>A0</p><p>B0</p><p>C0</p>"),
			note(2, "s", "base", "<p>A1</p><p>B0</p><p>C0</p>"),
			note(3, "t", "s", "<p>A2</p><p>B0</p><p>C0</p>"),
			note(4, "a", "t", "<p>A3</p><p>B0</p><p>C0</p>"),
			note(5, "x", "a", "<p>A4</p><p>B0</p><p>C0</p>"),
			note(6, "y", "t", "<p>Other</p><p>B0</p><p>C0</p>"),
			note(7, "l", "s", "<p>A1</p><p>B1</p><p>C0</p>"),
			note(8, "offline", "base", "<p>A0</p><p>B0</p><p>C1</p>"),
		}, "<p>A4</p><p>Other</p><p>B1</p><p>C1</p>"},
		{"offline edit of an earlier version", []*TaskComment{
			note(1, "base", "", "<p>A0</p><p>B0</p><p>C0</p>"+quote),
			note(2, "l", "base", "<p>A1</p><p>B0</p><p>C0</p>"+quote),
			note(3, "r", "base", "<p>A0</p><p>B1</p><p>C0</p>"),
			note(4, "u", "l,r,base", "<p>A2</p><p>B1</p><p>C0</p>"),
			note(5, "v", "base,r,l", "<p>A1</p><p>B2</p><p>C0</p>"),
			note(6, "offline", "base", "<p>A0</p><p>B0</p><p>C1</p>"),
		}, "<p>A2</p><p>B2</p><p>C1</p>"},
		{"another round following a late offline edit", []*TaskComment{
			note(1, "base", "", "<p>A0</p><p>B0</p><p>C0</p>"),
			note(2, "l", "base", "<p>A1</p><p>B0</p><p>C0</p>"),
			note(3, "r", "base", "<p>A0</p><p>B1</p><p>C0</p>"),
			note(4, "u", "l,r,base", "<p>A2</p><p>B1</p><p>C0</p>"),
			note(5, "v", "base,r,l", "<p>A1</p><p>B2</p><p>C0</p>"),
			note(6, "offline", "base", "<p>A0</p><p>B0</p><p>C1</p>"),
			note(7, "x", "u,v,offline", "<p>A3</p><p>B2</p><p>C1</p>"),
			note(8, "y", "u,v,offline", "<p>A2</p><p>B3</p><p>C1</p>"),
		}, "<p>A3</p><p>B3</p><p>C1</p>"},
		{"older sources missing", []*TaskComment{
			note(1, "l", "removed1", "<p>A1</p>"),
			note(2, "r", "removed2", "<p>B1</p>"),
			note(3, "u", "l,r", "<p>A2</p><p>B1</p>"),
			note(4, "v", "r,l", "<p>A1</p><p>B2</p>"),
		}, "<p>A2</p><p>B2</p>"},
		{"two independent initial versions", []*TaskComment{
			note(1, "l", taskTraceEmptyDayOrigin, "<p>A1</p>"),
			note(2, "r", taskTraceEmptyDayOrigin, "<p>B1</p>"),
			note(3, "u", "l,r", "<p>A2</p><p>B1</p>"),
			note(4, "v", "r,l", "<p>A1</p><p>B2</p>"),
		}, "<p>A2</p><p>B2</p>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for range 2 {
				slices.Reverse(tc.history)
				days := taskTraceMarkdownDaily(tc.history)
				require.Len(t, days, 1)
				require.Equal(t, tc.want, days[0].body)
				report := &TaskTracePeriodReview{From: now.Add(-time.Hour), Until: now.Add(time.Hour)}
				entries, err := report.collectEntries(tc.history, func(body string) (string, error) { return body, nil })
				require.NoError(t, err)
				require.Len(t, entries, 1)
				require.Equal(t, tc.want, entries[0].body)
			}
		})
	}
}

func TestTaskTraceDailyReviewGroupSafety(t *testing.T) {
	groups := map[string][]string{"l": {"l"}, "r": {"r"}, "both": {"both", "other"}}
	history := map[string]map[string]bool{
		"l":     {"left": true, "base": true},
		"r":     {"right": true, "base": true},
		"both":  {"left": true, "right": true, "base": true, "private": true},
		"other": {"left": true, "right": true, "base": true, "private": true},
	}
	hub := func() string {
		counts := map[string]int{}
		for _, row := range history {
			for parent := range row {
				counts[parent]++
			}
		}
		return taskTraceDailyReviewHub(groups, history, counts, len(history))
	}
	require.Equal(t, "both", hub())
	// A later edit shared by just one reviewer and one other writer
	// makes that reviewer's ancestry unsafe to represent the whole group.
	history["both"]["later"] = true
	history["l"]["later"] = true
	require.Empty(t, hub())
	history["other"]["later"] = true
	require.Equal(t, "both", hub())
	history["r"]["ambiguous"] = true
	history["l"]["ambiguous"] = true
	require.Empty(t, hub())
}

func TestTaskTraceDailyStaggeredReview(t *testing.T) {
	now := time.Date(2026, 12, 16, 13, 0, 0, 0, time.UTC)
	paragraphs := func(words string) string { return "<p>" + strings.ReplaceAll(words, " ", "</p><p>") + "</p>" }
	note := func(id int64, key, parents, words string) *TaskComment {
		return taskTraceBranchExportNote(id, key, "alice", parents, paragraphs(words), now.Add(time.Duration(id)*time.Minute))
	}
	check := func(t *testing.T, history []*TaskComment, want string) {
		t.Helper()
		for range 2 {
			slices.Reverse(history)
			days := taskTraceMarkdownDaily(history)
			require.Len(t, days, 1)
			require.Equal(t, paragraphs(want), days[0].body)
			report := &TaskTracePeriodReview{From: now.Add(-time.Hour), Until: now.Add(time.Hour)}
			entries, err := report.collectEntries(history, func(body string) (string, error) { return body, nil })
			require.NoError(t, err)
			require.Len(t, entries, 1)
			require.Equal(t, days[0].body, entries[0].body)
		}
	}

	// Only the reviewer saw both l and r. The editor of C still saw l,
	// so its A1 was inherited, not a competing edit of the first paragraph.
	for _, tc := range []struct{ name, review, want string }{
		{"correct", "A2 B1 C0 D0", "A2 B1 C1 D1"},
		{"remove", "B1 C0 D0", "B1 C1 D1"},
		{"revert", "A0 B1 C0 D0", "A0 B1 C1 D1"},
		{"both paragraphs", "A2 B2 C0 D0", "A2 B2 C1 D1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			history := []*TaskComment{
				note(1, "base", "", "A0 B0 C0 D0"),
				note(2, "l", "base", "A1 B0 C0 D0"),
				note(3, "r", "base", "A0 B1 C0 D0"),
				note(4, "review", "l,r,base", tc.review),
				note(5, "side", "l,base", "A1 B0 C1 D0"),
				note(6, "offline", "base", "A0 B0 C0 D1"),
			}
			check(t, history, tc.want)
			// Two later writers both started from that composite.
			history = append(history,
				note(7, "later", "review,side,offline", strings.Replace(tc.want, "C1", "C2", 1)),
				note(8, "last", "review,side,offline", strings.Replace(tc.want, "D1", "D2", 1)))
			check(t, history, strings.Replace(tc.want, "C1 D1", "C2 D2", 1))
		})
	}

	// The reviewer saw L and R, but neither side editor saw both.
	for _, tc := range []struct{ name, review, left, right, want string }{
		{"crossed", "A2 B2", "A1", "B1", "A2 B2"},
		{"crossed revert", "A0 B0", "A1", "B1", "A0 B0"},
		{"crossed removal", "", "A1", "B1", ""},
		{"crossed conflicts", "A2 B2", "A3", "B3", "A2 A3 B2 B3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			history := []*TaskComment{
				note(1, "base", "", "A0 B0 C0 D0 E0"),
				note(2, "l", "base", "A1 B0 C0 D0 E0"),
				note(3, "r", "base", "A0 B1 C0 D0 E0"),
				note(4, "review", "l,r,base", strings.TrimSpace(tc.review+" C0 D0 E0")),
				note(5, "left", "l,base", tc.left+" B0 C1 D0 E0"),
				note(6, "right", "r,base", "A0 "+tc.right+" C0 D1 E0"),
				note(7, "offline", "base", "A0 B0 C0 D0 E1"),
			}
			check(t, history[:6], strings.TrimSpace(tc.want+" C1 D1 E0"))
			check(t, history, strings.TrimSpace(tc.want+" C1 D1 E1"))
		})
	}
	for _, tc := range []struct{ name, review, other, parents, want string }{
		{"two reviewers", "A2 B1", "A1 B2 C0 D0 E0", "l,r,base", "A2 B2 C1 D1 E0"},
		{"two reversions", "A0 B1", "A1 B0 C0 D0 E0", "l,r,base", "A0 B0 C1 D1 E0"},
		{"reviewer removed a paragraph", "B1", "A1 B2 C0 D0 E0", "l,r,base", "B2 C1 D1 E0"},
		{"two left writers", "A2 B1", "A1 B0 C0 D0 E1", "l,base", "A2 B1 C1 D1 E1"},
		{"reviewers disagree", "A2 B1", "A3 B1 C0 D0 E0", "l,r,base", "A2 A3 B1 C1 D1 E0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			history := []*TaskComment{
				note(1, "base", "", "A0 B0 C0 D0 E0"),
				note(2, "l", "base", "A1 B0 C0 D0 E0"),
				note(3, "r", "base", "A0 B1 C0 D0 E0"),
				note(4, "review", "l,r,base", tc.review+" C0 D0 E0"),
				note(5, "left", "l,base", "A1 B0 C1 D0 E0"),
				note(6, "right", "r,base", "A0 B1 C0 D1 E0"),
				note(7, "second", tc.parents, tc.other),
			}
			check(t, history, tc.want)
			const parents = "review,left,right,second,l,r,base"
			history = append(history,
				note(8, "later", parents, strings.Replace(tc.want, "C1", "C2", 1)),
				note(9, "last", parents, strings.Replace(tc.want, "D1", "D2", 1)))
			check(t, history, strings.Replace(tc.want, "C1 D1", "C2 D2", 1))
		})
	}

	t.Run("crossed partial history", func(t *testing.T) {
		// The missing comparison with l invalidates the entire special case.
		check(t, []*TaskComment{
			note(1, "base", "", "A0 B0 C0 D0 E0"),
			note(3, "r", "base", "A0 B1 C0 D0 E0"),
			note(4, "review", "l,r,base", "A2 B2 C0 D0 E0"),
			note(5, "left", "l,base", "A1 B0 C1 D0 E0"),
			note(6, "right", "r,base", "A0 B1 C0 D1 E0"),
			note(7, "offline", "base", "A0 B0 C0 D0 E1"),
		}, "A2 A1 B2 B1 C1 D1 E1")
	})

	t.Run("one of two shared parents withdrawn", func(t *testing.T) {
		// The surviving parent alone cannot tell us what the pair displayed.
		// In particular, its A1 might be a new correction in the second edit.
		check(t, []*TaskComment{
			note(1, "base", "", "A0 B0"),
			note(2, "l", "base", "A1 B0"),
			note(4, "first", "l,removed,base", "A2 B1"),
			note(5, "second", "l,removed,base", "A1 B2"),
		}, "A2 B1 A1 B2")
	})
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

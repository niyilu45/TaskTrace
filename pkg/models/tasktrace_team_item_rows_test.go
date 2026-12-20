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

func TestTaskTraceTeamOutstandingNestedRows(t *testing.T) {
	const schedule = ` data-reminder="2030-01-02T01:00:00Z" data-reminder-repeat="{&quot;weekdays&quot;:[1,3]}"`
	const heading = `<h3 data-tasktrace-comment-type="outstanding">List</h3>`
	const note = `<aside data-tasktrace-outstanding-note="true" hidden><h3>Note</h3><ul>` +
		`<li data-id="entry" data-priority="1">Nested</li><li data-id="other">Bullet</li></ul></aside>`
	const row = `<li data-id="entry" data-priority="4"` + schedule + `>Original` + note + `</li>`
	for _, body := range []string{
		heading + `<ul>` + row + `</ul>`,
		`<ul>` + row + `</ul>`,
		row,
		`<ul><li data-id="prefix">Prefix</li></ul>` + heading + `<ul>` + row + `</ul><ul><li data-id="extra">Extra</li></ul>`,
	} {
		require.Equal(t, map[string]string{"entry": "4"}, taskTraceTeamOutstandingPriorities(body))
		clean := taskTraceTeamStripOutstandingPriorities(body)
		require.NotContains(t, clean, "data-priority")
		items, order := taskTraceTeamOutstandingItems(clean)
		require.Equal(t, []string{"entry"}, order)
		require.Len(t, items, 1)
		require.Contains(t, items["entry"], "Original")
		require.Contains(t, items["entry"], "Nested")
		require.Contains(t, items["entry"], "Bullet")
		rebuilt := taskTraceTeamApplyOutstandingPriorities(taskTraceTeamOutstandingHTML(items, order), map[string]string{"entry": "3"})
		require.Equal(t, 1, strings.Count(rebuilt, "data-priority"))
		_, nodes := taskTraceTeamOutstandingNodes(rebuilt)
		require.Len(t, nodes, 1)
		require.Equal(t, "2030-01-02T01:00:00Z", taskTraceAttribute(nodes[0], "data-reminder"))
		require.JSONEq(t, `{"weekdays":[1,3]}`, taskTraceAttribute(nodes[0], "data-reminder-repeat"))
		again, ids := taskTraceTeamOutstandingItems(rebuilt)
		require.Equal(t, items, again)
		require.Equal(t, order, ids)
	}
}

func TestTaskTraceTeamPartialOutstandingState(t *testing.T) {
	const completed = ` data-done="true" data-completed-at="2026-12-15T01:00:00Z"`
	const reminder = ` data-reminder="2030-01-02T01:00:00Z" data-reminder-repeat="weekly"`
	const progress = ` data-progress="60"`
	const marker = `<span data-tasktrace-outstanding-state="true" hidden data-priority="1"` + completed + reminder + progress + `></span>`
	const note = `<aside data-tasktrace-outstanding-note="true"><h3>Note</h3><ul><li data-id="bullet">Details</li></ul></aside>`
	for _, tc := range []struct {
		name, outer, expected string
	}{
		{"legacy", "", completed + reminder + progress},
		{"explicit zero", ` data-progress="0"`, completed + reminder + ` data-progress="0"`},
		{"reopened", ` data-done="false" data-completed-at="old"`, reminder + progress},
		{"checked again", ` data-done="true"`, ` data-done="true"` + reminder + progress},
		{"new timestamp", ` data-completed-at="new"`, ` data-done="true" data-completed-at="new"` + reminder + progress},
		{"rescheduled", ` data-reminder="new"`, completed + ` data-reminder="new"` + progress},
		{"cleared", ` data-reminder=""`, completed + progress},
		{"cleared repeat", ` data-reminder-repeat=""`, completed + progress},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `<ul><li data-id="row" data-priority="4"` + tc.outer + `>` +
				`<span data-tasktrace-outstanding-state="true" data-progress="30"></span>` + marker + `Title` + note + `</li></ul>`
			list, err := taskTraceParseOutstanding([]*TaskComment{{Comment: body}})
			require.NoError(t, err)
			require.Len(t, list.items, 1)
			require.Equal(t, "row", list.items[0].id)
			require.Contains(t, list.items[0].metadata, `data-priority="4"`)
			require.NotContains(t, list.items[0].content, "data-tasktrace-outstanding-state")
			require.NotContains(t, taskTraceTeamStripOutstandingPriorities(body), "data-priority")
			items, ids := taskTraceTeamOutstandingItems(body)
			require.Equal(t, []string{"row"}, ids)
			content, state := taskTraceTeamOutstandingState(items["row"])
			require.Equal(t, tc.expected, state)
			require.Equal(t, list.items[0].content, content)
			require.Contains(t, content, "Details")
			for _, rebuilt := range []string{list.render(), taskTraceTeamOutstandingHTML(items, ids)} {
				again, order := taskTraceTeamOutstandingItems(rebuilt)
				require.Equal(t, items, again)
				require.Equal(t, ids, order)
			}
		})
	}
}

func TestTaskTraceTeamNoteProgressDoesNotOverrideItem(t *testing.T) {
	const marker = `<span data-tasktrace-outstanding-state="true" hidden data-progress="70"></span>`
	const note = `<aside data-tasktrace-outstanding-note="true"><ul><li data-progress="0">` + marker + `Bullet</li></ul></aside>`
	const base = `<span data-tasktrace-outstanding-state="true" hidden data-progress="40"></span>Original`
	_, found := taskTraceOutstandingCompletionAttribute("Edited" + note)
	require.False(t, found)
	value := taskTraceRetainOutstandingCompletion("Edited"+note, base)
	progress, found := taskTraceOutstandingCompletionAttribute(value)
	require.True(t, found)
	require.Equal(t, 40, progress)
	require.Contains(t, value, "Bullet")
	require.Contains(t, value, `data-progress="70"`)
	require.Equal(t, value, taskTraceRetainOutstandingCompletion(value, base))
}

func TestTaskTraceTeamHistoryCannotReplaceChecklist(t *testing.T) {
	const liveList = `<h3 data-tasktrace-comment-type="outstanding">List</h3><ul><li data-id="live">Real</li></ul>`
	const pasted = `<p data-tasktrace-comment-type="item-activity" data-item-id="other" data-tasktrace-item-action="delete" data-tasktrace-local="true">Pasted</p>`
	const quoted = `<section data-tasktrace-review-change="1" data-review-added="true" hidden><div data-review-field="after">` +
		`<aside data-tasktrace-outstanding-note="true">` + liveList + pasted + `</aside>` +
		`<section data-tasktrace-review-change="1"><div data-review-field="after">Nested</div></section></div></section>`
	const activity = `<div><p data-tasktrace-comment-type="item-activity" data-item-id="live">Updated</p></div>` + quoted
	for _, history := range []string{activity, quoted} {
		require.False(t, taskTraceTeamIsOutstanding(history))
		require.False(t, taskTraceOutstandingLocalActivity(history))
		require.False(t, taskTraceOutstandingDeletionActivity(history, "other"))
		rows, ids := taskTraceTeamOutstandingItems(history)
		require.Empty(t, rows)
		require.Empty(t, ids)
		list, err := taskTraceParseOutstanding([]*TaskComment{
			{ID: 10, Comment: liveList},
			{ID: 11, Comment: history},
		})
		require.NoError(t, err)
		require.NotNil(t, list.comment)
		require.Equal(t, int64(10), list.comment.ID)
		require.Equal(t, []string{"live"}, taskTraceIDs(list))
		added, fields, found := taskTraceReviewSnapshot(history)
		require.True(t, found && added)
		require.Contains(t, fields["after"], "Real")
		wire := taskTraceTeamQuoteHistory(history)
		require.Equal(t, wire, taskTraceTeamQuoteHistory(wire))
		require.NotContains(t, wire, "data-tasktrace-outstanding-note")
		require.NotContains(t, wire, `data-tasktrace-comment-type="outstanding"`)
		require.NotContains(t, wire, "<h3")
		require.Equal(t, taskTraceActivityItem(history), taskTraceActivityItem(wire))
		_, restored, ok := taskTraceReviewSnapshot(wire)
		require.True(t, ok)
		require.Equal(t, fields, restored)
	}

	require.Equal(t, "live", taskTraceActivityItem(activity))
	require.Empty(t, taskTraceActivityItem(quoted))
	require.True(t, taskTraceOutstandingDeletionActivity(pasted, "other"))
	require.True(t, taskTraceOutstandingLocalActivity(pasted))
	legacy := `<ul><li data-id="row"><aside data-tasktrace-outstanding-note>` + activity + `</aside></li></ul>`
	require.True(t, taskTraceTeamIsOutstanding(legacy))
	require.Equal(t, legacy, taskTraceTeamQuoteHistory(legacy))
	require.False(t, taskTraceOutstandingLocalActivity(legacy))
	require.False(t, taskTraceOutstandingDeletionActivity(legacy, "other"))
}

func TestTaskTraceTeamNestedMemoOwnership(t *testing.T) {
	const child = `<ul><li><aside data-tasktrace-outstanding-note="true">Child</aside></li></ul>`
	row := taskTraceOutstandingItem{content: `Title` + child +
		`<div><aside data-tasktrace-outstanding-note>First` + child + `</aside></div>` +
		`<aside data-tasktrace-outstanding-note="true">Second</aside>`}
	title, note := taskTraceReviewItemParts(row)
	require.Equal(t, "Title"+child+"<div></div>", title)
	require.Equal(t, "First"+child+"Second", note)
}

func TestTaskTraceTeamOutstandingLegacyIDs(t *testing.T) {
	const body = `<h3 data-tasktrace-comment-type="outstanding">List</h3><ul>` +
		`<li data-priority="5" data-progress="40">Unnamed</li>` +
		`<li data-id="item-0">Named</li><li data-id="item-0-1">Reserved</li>` +
		`<li data-id="">Empty</li><li data-id="item-0" data-priority="1">Duplicate</li></ul>`
	items, order := taskTraceTeamOutstandingItems(body)
	require.Equal(t, []string{
		"item-0-2",
		"item-0",
		"item-0-1",
		"item-3",
		"item-4",
	}, order)
	local, err := taskTraceParseOutstanding([]*TaskComment{{Comment: body}})
	require.NoError(t, err)
	require.NoError(t, taskTraceValidateItemIDs(local.items))
	require.Equal(t, order, taskTraceIDs(local))
	require.Contains(t, items["item-0-2"], "Unnamed")
	require.Contains(t, items["item-0-2"], `data-progress="40"`)
	require.Equal(t, "Named", items["item-0"])
	require.Equal(t, "Reserved", items["item-0-1"])
	require.Equal(t, "Empty", items["item-3"])
	require.Equal(t, "Duplicate", items["item-4"])
	priorities := taskTraceTeamOutstandingPriorities(body)
	require.Equal(t, map[string]string{
		"item-0-2": "5",
		"item-4":   "1",
	}, priorities)
	require.NotContains(t, taskTraceTeamStripOutstandingPriorities(body), "data-priority")

	// A later edit or reorder must keep the IDs written at the first sync.
	items["item-0-2"] = strings.ReplaceAll(items["item-0-2"], "Unnamed", "Revised")
	order[0], order[3] = order[3], order[0]
	rebuilt := taskTraceTeamApplyOutstandingPriorities(taskTraceTeamOutstandingHTML(items, order), priorities)
	again, ids := taskTraceTeamOutstandingItems(rebuilt)
	require.Equal(t, items, again)
	require.Equal(t, order, ids)
	require.Equal(t, priorities, taskTraceTeamOutstandingPriorities(rebuilt))
	list, err := taskTraceParseOutstanding([]*TaskComment{{Comment: rebuilt}})
	require.NoError(t, err)
	require.NoError(t, taskTraceValidateItemIDs(list.items))
	require.Len(t, list.items, len(ids))
	for i, row := range list.items {
		require.Equal(t, ids[i], row.id)
	}
}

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

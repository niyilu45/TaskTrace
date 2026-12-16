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

	"github.com/stretchr/testify/require"
)

func TestTaskTraceTeamSeparateItemChoices(t *testing.T) {
	const field = "outstanding:entry"
	base := teamItemParts{}
	base.fields[itemBody] = "Initial"
	base.fields[itemNote] = "<p>Original</p>"
	base.fields[itemProgress] = "70"
	left, right := base, base
	left.fields[itemBody] = "Title"
	left.fields[itemCompletion] = "true"
	left.completedAt = "2026-11-19T10:00:00Z"
	left.fields[itemReminder] = ` data-reminder="2026-11-21T09:00:00Z" data-reminder-repeat="left"`
	right.fields[itemNote] = `<p>Other <img src="tasktrace-team-attachment:abc"/></p>`
	right.fields[itemReminder] = ` data-reminder="2026-11-23T09:00:00Z" data-reminder-repeat="right"`
	conflict := TaskTraceTeamConflict{
		Field: field, Base: base.render(),
		Options: []TaskTraceTeamConflictOption{{Value: left.render()}, {Value: right.render(), Preview: "local preview"}},
	}
	names, _ := conflict.itemChoices()
	require.Equal(t, []string{"content", "note", "done", "reminder"}, names)
	selection := TaskTraceTeamResolution{ItemChoices: map[string]int{"content": 1, "note": 2, "done": 1, "reminder": 2}}
	result, err := conflict.resolveValue(selection)
	require.NoError(t, err)
	expected := left
	expected.copyField(itemNote, right)
	expected.copyField(itemReminder, right)
	require.Equal(t, expected, parseTeamItemParts(result))
	selection.ItemChoices["done"] = 0
	result, err = conflict.resolveValue(selection)
	require.NoError(t, err)
	require.NotContains(t, result, "data-completed-at")
	require.Contains(t, result, `data-progress="70"`)
	for _, index := range []int{-1, 3} {
		selection.ItemChoices["done"] = index
		_, err = conflict.resolveValue(selection)
		require.Error(t, err)
	}
	selection.ItemChoices["done"] = 0
	selection.Value = "unreviewed"
	_, err = conflict.resolveValue(selection)
	require.Error(t, err)
	result, err = conflict.resolveValue(TaskTraceTeamResolution{Value: left.render()})
	require.NoError(t, err)
	require.Equal(t, left.render(), result)
}

func TestTaskTraceTeamWholeItemChoices(t *testing.T) {
	for _, conflict := range []TaskTraceTeamConflict{
		{Field: "outstanding:one", Base: "old", Options: []TaskTraceTeamConflictOption{{Value: "changed"}}},
		{Field: "outstanding:one", Base: "old", Options: []TaskTraceTeamConflictOption{{Value: "edited"}, {Value: ""}}},
		{Field: "outstanding:one", Options: []TaskTraceTeamConflictOption{{Value: "new"}}},
		{Field: "title", Base: "old", Options: []TaskTraceTeamConflictOption{{Value: "new"}}},
	} {
		names, _ := conflict.itemChoices()
		require.Empty(t, names)
		_, err := conflict.resolveValue(TaskTraceTeamResolution{ItemChoices: map[string]int{"content": 1, "note": 0}})
		require.Error(t, err)
		choice := conflict.Options[len(conflict.Options)-1].Value
		result, err := conflict.resolveValue(TaskTraceTeamResolution{Value: choice})
		require.NoError(t, err)
		require.Equal(t, choice, result)
	}
}

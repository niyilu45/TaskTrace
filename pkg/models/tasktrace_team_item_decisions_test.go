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

func TestTaskTraceReapplyTitleDecision(t *testing.T) {
	img := func(digit string) string {
		return `<img src="tasktrace-team-attachment:` + strings.Repeat(digit, 64) + `"/>`
	}
	a, b, c := img("a"), img("b"), img("c")
	conflict := func(left, right string) TaskTraceTeamConflict {
		return TaskTraceTeamConflict{Field: "outstanding:entry", Base: left, Options: []TaskTraceTeamConflictOption{
			{Author: "first", Value: left},
			{Author: "second", Value: right},
		}}
	}
	for _, tc := range []struct {
		name, left, right, newLeft, newRight string
		want                                 bool
	}{
		{"removed shared picture", "Left" + c, "Right" + c, "Left", "Right", true},
		{"changed shared title", "Old" + a, "Old" + b, "New" + a, "New" + b, true},
		{"changed disputed title", "Left" + c, "Right" + c, "Edited", "Right", false},
		{"changed disputed photo", "Old" + a, "Old" + b, "New" + a, "New" + c, false},
		{"edited one alternative only", "Left" + c, "Right" + c, "Left", "Right" + c, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original, fresh := conflict(tc.left, tc.right), conflict(tc.newLeft, tc.newRight)
			for i, choice := range original.Options {
				got, ok := original.reapplyItemChoice(fresh, choice.Value)
				require.Equal(t, tc.want, ok)
				if ok {
					require.Equal(t, parseTeamItemParts(fresh.Options[i].Value), parseTeamItemParts(got))
				}
			}
		})
	}
}

func TestTaskTraceReapplyNoteDecision(t *testing.T) {
	img := func(digit string) string {
		return `<img src="tasktrace-team-attachment:` + strings.Repeat(digit, 64) + `"/>`
	}
	a, b, c := img("a"), img("b"), img("c")
	conflict := func(left, right string) TaskTraceTeamConflict {
		version := func(note string) string {
			entry := teamItemParts{}
			entry.fields[itemBody] = "Heading"
			entry.fields[itemNote] = "<p>" + note + "</p>"
			return entry.render()
		}
		return TaskTraceTeamConflict{Field: "outstanding:entry", Base: version(left), Options: []TaskTraceTeamConflictOption{
			{Author: "first", Value: version(left)},
			{Author: "second", Value: version(right)},
		}}
	}
	for _, tc := range []struct {
		name, left, right, newLeft, newRight string
		want                                 bool
	}{
		{"caption", "Memo" + a, "Memo" + b, "New" + a, "New" + b, true},
		{"separate paragraph", "Left</p><p>Old", "Right</p><p>Old", "Left</p><p>Updated", "Right</p><p>Updated", true},
		{"last picture removed", "Left" + c, "Right" + c, "Left", "Right", true},
		{"picture appended", "Left" + a, "Right" + b, "Left" + a + c, "Right" + b + c, true},
		{"picture removed", "Left" + c + a, "Right" + c + b, "Left" + a, "Right" + b, true},
		{"new caption", "Left" + a, "Right" + b, "Revised" + a, "Right" + b, false},
		{"new picture", "Memo" + a, "Memo" + b, "Memo" + c, "Memo" + b, false},
		{"one alternative changed", "Left" + a, "Right" + b, "Left" + a, "Right" + b + c, false},
		{"replaced both captions", "Left", "Right", "First", "Second", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original, fresh := conflict(tc.left, tc.right), conflict(tc.newLeft, tc.newRight)
			for i, choice := range original.Options {
				got, ok := original.reapplyItemChoice(fresh, choice.Value)
				require.Equal(t, tc.want, ok)
				if ok {
					require.Equal(t, parseTeamItemParts(fresh.Options[i].Value), parseTeamItemParts(got))
				}
			}
		})
	}
}

func TestTaskTraceReapplyDescription(t *testing.T) {
	conflict := func(extra string) TaskTraceTeamConflict {
		first := "<p>First<br/>Tail" + extra + "</p>"
		return TaskTraceTeamConflict{Field: "description", Base: first, Options: []TaskTraceTeamConflictOption{
			{Author: "alice", Value: first},
			{Author: "bob", Value: "<p>Second<br/>Tail" + extra + "</p>"},
		}}
	}
	reviewed, fresh := conflict(""), conflict("<br/>Extra")
	chosen := reviewed.Options[1].Value
	value, ok := reviewed.reapplyDescription(fresh, chosen)
	require.True(t, ok)
	require.Equal(t, fresh.Options[1].Value, value)
	restored, ok := fresh.reapplyDescription(reviewed, value)
	require.True(t, ok)
	require.Equal(t, chosen, restored)
	_, ok = reviewed.reapplyDescription(fresh, "<p>Not a choice</p>")
	require.False(t, ok)
	for name, change := range map[string]func(*TaskTraceTeamConflict){
		"withdrawn":      func(c *TaskTraceTeamConflict) { c.Options = c.Options[:1] },
		"another author": func(c *TaskTraceTeamConflict) { c.Options[1].Author = "eve" },
		"additional option": func(c *TaskTraceTeamConflict) {
			c.Options = append(c.Options, TaskTraceTeamConflictOption{Author: "eve", Value: "<p>Third</p>"})
		},
		"one sided edit": func(c *TaskTraceTeamConflict) { c.Options[1].Value = chosen },
		"replaced disputed line": func(c *TaskTraceTeamConflict) {
			c.Options[1].Value = strings.Replace(c.Options[1].Value, "Second", "Third", 1)
		},
		"removed choice": func(c *TaskTraceTeamConflict) { c.Options[1].Value = "" },
		"missing base":   func(c *TaskTraceTeamConflict) { c.Base = "" },
	} {
		t.Run(name, func(t *testing.T) {
			current := conflict("<br/>Extra")
			change(&current)
			_, accepted := reviewed.reapplyDescription(current, chosen)
			require.False(t, accepted)
		})
	}
}

func TestTaskTraceSharedLineEdges(t *testing.T) {
	merge := func(left, right string) string {
		return taskTraceMarkdownBranchBody("<p>A</p>", []string{"<p>" + left + "</p>", "<p>" + right + "</p>"})
	}
	require.Equal(t, "<p>X<br/>Z<br/>A<br/>Y<br/>W</p>", merge("X<br/>A<br/>Y", "Z<br/>A<br/>W"))
	require.Equal(t, "<p>A<br/>X<br/>Y</p>", merge("A<br/>X", "A<br/>X<br/>Y"))
	require.Equal(t, "<p>A<br/>X<br/>Y</p><p>A<br/>Y<br/>Z</p>", merge("A<br/>X<br/>Y", "A<br/>Y<br/>Z"))
}

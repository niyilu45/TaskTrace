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

func TestTaskTraceUndoChecklist(t *testing.T) {
	const prefix = `<h3 data-tasktrace-comment-type="outstanding">TaskTrace outstanding</h3><ul>`
	const first = `<li data-id="one" data-priority="1">First</li>`
	const second = `<li data-id="two">Second</li>`
	const third = `<li data-id="three">Third</li>`
	const fourth = `<li data-id="four">Fourth</li>`
	const renamed = `<li data-id="two">Edited</li>`
	const later = `<li data-id="two">Newer</li>`
	const progress = `<li data-id="two" data-progress="40" data-priority="2">Edited</li>`
	list := func(body string) taskTraceUndoList {
		t.Helper()
		v, ok := taskTraceUndoListOf(prefix + body + "</ul>")
		require.True(t, ok)
		return v
	}

	t.Run("preserve new rows local priorities and simultaneous progress", func(t *testing.T) {
		current := list(fourth + progress + third)
		removed, err := current.reverse(list(first+second), list(renamed+third))
		require.NoError(t, err)
		require.Equal(t, []string{"three"}, removed)
		require.Equal(t, []string{"four", "one", "two"}, current.order)
		require.Equal(t, "1", current.priorities["one"])
		require.Equal(t, "2", current.priorities["two"])
		require.Contains(t, current.items["two"], "Second")
		require.Contains(t, current.items["two"], `data-progress="40"`)
	})
	t.Run("protect later edits removals reuse and reordering", func(t *testing.T) {
		for _, edits := range [][3]string{
			{second, renamed, later},
			{second, renamed, third},
			{"", second, progress},
			{second, "", later},
			{first + second, second + first, second + first + third},
		} {
			current := list(edits[2])
			_, err := current.reverse(list(edits[0]), list(edits[1]))
			require.ErrorAs(t, err, new(ErrTaskTraceUndoConflict))
		}
	})
	t.Run("keep nested bullets separate from real rows", func(t *testing.T) {
		row := func(title, bullet string) string {
			return `<li data-id="two">` + title +
				`<aside data-tasktrace-outstanding-note="true" hidden><ul><li data-id="one">` + bullet +
				`<ol><li>Plain</li><li data-id="two">Nested</li></ol></li></ul></aside></li>`
		}
		before := list(first + row("Original", "Memo"))
		after := list(first + row("Edited", "Memo"))
		current := list(first + row("Edited", "Later") + third)
		removed, err := current.reverse(before, after)
		require.NoError(t, err)
		require.Empty(t, removed)
		restored, ok := taskTraceUndoListOf(current.render())
		require.True(t, ok)
		require.Equal(t, []string{
			"one",
			"two",
			"three",
		}, restored.order)
		require.Equal(t, "First", restored.items["one"])
		parts := parseTeamItemParts(restored.items["two"])
		require.Equal(t, "Original", parts.fields[itemBody])
		require.Equal(t, `<ul><li data-id="one">Later<ol><li>Plain</li><li data-id="two">Nested</li></ol></li></ul>`, parts.fields[itemNote])

		current = list(first + row("Edited", "Later"))
		_, err = current.reverse(list(first+row("Edited", "Old")), after)
		require.ErrorAs(t, err, new(ErrTaskTraceUndoConflict))
		_, err = current.reverse(list(first), after)
		require.ErrorAs(t, err, new(ErrTaskTraceUndoConflict))
	})
	t.Run("keep ambiguous or mixed records on strict path", func(t *testing.T) {
		const note = `<aside data-tasktrace-outstanding-note="true" hidden><ul>` + second + "</ul></aside>"
		for _, body := range []string{
			prefix + `<li>Missing` + note + "</li></ul>",
			prefix + `<li data-id=" ">Blank` + note + "</li></ul>",
			prefix + second + `<li data-id="two">Duplicate` + note + "</li></ul>",
			prefix + `<li data-id="one">Ambiguous` + note + note + "</li></ul>",
			prefix + `<li data-id="one">Nested<div>` + note + "</div></li></ul>",
			prefix + first + first + "</ul>",
			prefix + first + "</ul><p>Additional text</p>",
			prefix + `<li data-id="two">Title<ul>` + second + "</ul></li></ul>",
			prefix + "<li>Missing ID</li></ul>",
			"<p>Progress</p>",
		} {
			_, ok := taskTraceUndoListOf(body)
			require.False(t, ok)
		}
	})
}

func TestTaskTraceUndoIndependentNotePicture(t *testing.T) {
	const a = `<img src="/api/v1/tasks/7/attachments/3"/>`
	const b = `<img src="/api/v1/tasks/7/attachments/4"/>`
	const c = `<img src="/api/v1/tasks/7/attachments/5"/>`
	row := func(value string) string {
		return `Body<aside data-tasktrace-outstanding-note="true" hidden=""><p>` + value + "</p></aside>"
	}
	for _, tc := range []struct{ before, saved, current, want string }{
		{"Memo", "Memo" + b, "Left" + a + b, "Left" + a},
		{"Memo", "Memo" + b, "Left" + a + b + c, "Left" + a + c},
		{"Memo", "Memo" + b, "Right" + b + a, "Right" + a},
		{"Memo", "Edited", "Edited" + a, "Memo" + a},
		{"Memo" + b, "Memo", "Updated", "Updated" + b},
	} {
		value, ok := taskTraceUndoItemValue(row(tc.before), row(tc.saved), row(tc.current))
		require.True(t, ok)
		require.Equal(t, "<p>"+tc.want+"</p>", parseTeamItemParts(value).fields[itemNote])
	}
	for _, tc := range []struct{ before, saved, current string }{
		{"Memo", "Memo" + b, "New" + a},
		{"Memo", "Edited", "Revised" + a},
		{"Memo", "Memo" + a + b, "Memo" + b + a},
	} {
		_, ok := taskTraceUndoItemValue(row(tc.before), row(tc.saved), row(tc.current))
		require.False(t, ok)
	}
}

func TestTaskTraceUndoIndependentText(t *testing.T) {
	const picture = `<img src="/api/v1/tasks/7/attachments/3"/>`
	const note = `<aside data-tasktrace-outstanding-note="true" hidden=""><p>One</p><p>Two</p></aside>`
	const draft = `<aside data-tasktrace-outstanding-note="true" hidden=""><p>Draft</p><p>Two</p></aside>`
	const other = `<aside data-tasktrace-outstanding-note="true" hidden=""><p>Draft</p><p>Revised</p></aside>`

	got, ok := taskTraceUndoText("<p>One</p>", "<p>Draft</p>", "<p>Draft</p>"+picture, taskTracePlanParagraphs)
	require.True(t, ok)
	require.Equal(t, "<p>One</p>"+picture, got)
	got, ok = taskTraceUndoItemValue("Body"+note, "Body"+draft, "Body"+picture+other)
	require.True(t, ok)
	require.Contains(t, got, "Body"+picture)
	require.Contains(t, got, "<p>One</p><p>Revised</p>")
	got, ok = taskTraceUndoItemValue("Body", "Revised", "Revised"+picture)
	require.True(t, ok)
	require.Contains(t, got, "Body"+picture)
	_, ok = taskTraceUndoText("<p>First</p>", "<p>Draft</p>", "<p>Other</p>", taskTracePlanParagraphs)
	require.False(t, ok)
	_, ok = taskTraceUndoText("<p>First</p>", "<p>Draft</p>", "<p>Draft</p><p>tasktrace-team-attachment:test</p>", taskTracePlanParagraphs)
	require.False(t, ok)
	_, ok = taskTraceUndoItemValue("Body"+note, "Body"+draft, "Body"+note)
	require.False(t, ok)
}

func TestTaskTraceUndoFirstGallery(t *testing.T) {
	const a = `<img src="/api/v1/tasks/7/attachments/3"/>`
	const b = `<img src="/api/v1/tasks/7/attachments/4"/>`
	const c = `<img src="/api/v1/tasks/7/attachments/5"/>`
	const d = `<img src="/api/v1/tasks/7/attachments/6"/>`
	paragraph := func(body string) string { return "<p>" + body + "</p>" }
	note := func(body string) string {
		return `<aside data-tasktrace-outstanding-note="true" hidden="">` + body + `</aside>`
	}

	got, ok := taskTraceUndoItemValue("Title", "Title"+b+c, "Renamed"+a+b+c+d)
	require.True(t, ok)
	require.Equal(t, "Renamed"+a+d, parseTeamItemParts(got).fields[itemBody])

	got, ok = taskTraceUndoItemValue("Title", "Title"+note(paragraph(b)), "Later"+note(paragraph(b)+paragraph(a)))
	require.True(t, ok)
	parts := parseTeamItemParts(got)
	require.Equal(t, "Later", parts.fields[itemBody])
	require.Equal(t, paragraph(a), parts.fields[itemNote])

	for _, live := range []string{
		a + d,
		a + b + b + c,
		a + b + d + c,
		a + c + b,
		a + paragraph(b) + c,
		a + b + paragraph(c),
	} {
		_, ok = taskTraceUndoItemValue("Title", "Title"+b+c, "Title"+live)
		require.False(t, ok, "ambiguous gallery %s", live)
	}
	_, ok = taskTraceUndoItemValue("Title", "Title"+b, "Title"+a+paragraph(b))
	require.False(t, ok)
	_, ok = taskTraceUndoItemValue("Title", "Draft"+b, "Later"+a+b)
	require.False(t, ok)
	_, ok = taskTraceUndoItemValue("Title", "Title"+note(paragraph(b)), "Title"+note(paragraph(c)))
	require.False(t, ok)
}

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

	"github.com/stretchr/testify/require"
)

func TestTaskTraceItemTitleAndPhotos(t *testing.T) {
	picture := func(id string) string {
		return `<img alt="photo" src="tasktrace-team-attachment:` + strings.Repeat(id, 64) + `"/>`
	}
	a, b, c, d := picture("a"), picture("b"), picture("c"), picture("d")
	const name = "<p>Original</p>"
	const other = "<p>Other</p>"
	const later = "<p>New</p>"
	for _, tc := range []struct {
		name, base, shared, left, right, want string
	}{
		{"rename and first picture", name, name, other, name + a, other + a},
		{"rename and removal", name + a + b, name + a + b, other + a + b, name + b, other + b},
		{"renamed while offline", name + a, other + a, name + a + b, name + a, other + a + b},
		{"first additions", name, name, name + b, name + a, name + a + b},
		{"addition already received", name, name + b, name + b, name + a, name + b + a},
		{"one picture replaced on each device", name + a + b, name + a + b, name + c + b, name + a + d, name + c + d},
		{"raw and wrapped", "One", "One", "Two", "One<p>" + a + "</p>", "Two<p>" + a + "</p>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changes := []taskTraceParagraphEdit{{tc.base, tc.left}, {tc.base, tc.right}}
			for range 2 {
				plan, ok := taskTracePlanTitle(tc.shared, changes)
				require.True(t, ok)
				require.False(t, plan.disputed)
				require.Equal(t, tc.want, plan.base)
				slices.Reverse(changes)
			}
		})
	}
	plan, ok := taskTracePlanTitle(name, []taskTraceParagraphEdit{{name, other}, {name, later}, {name, name + a}})
	require.True(t, ok)
	require.True(t, plan.disputed)
	require.Equal(t, name+a, plan.base)
	require.Equal(t, []string{other + a, later + a, name + a}, plan.choices)
	plan, ok = taskTracePlanTitle(name+a, []taskTraceParagraphEdit{{name + a, name + c}, {name + a, name + d}, {name + a, other + a}})
	require.True(t, ok)
	require.True(t, plan.disputed)
	require.Equal(t, []string{other + c, other + d, other + a}, plan.choices)

	for _, unsafe := range []string{
		name + `<img src="/api/v1/tasks/1/attachments/1"/>`,
		name + `<img src="tasktrace-team-attachment:local"/>`,
		name + a + a, name + a + "<p>interleaved</p>" + b, name + a + "<p>caption</p>",
	} {
		_, ok := taskTracePlanTitle(name, []taskTraceParagraphEdit{{name, unsafe}, {name, other}})
		require.False(t, ok)
	}
}

func TestTaskTraceSharedInlinePhotoChanges(t *testing.T) {
	picture := func(id string) string {
		return `<img src="tasktrace-team-attachment:` + strings.Repeat(id, 64) + `"/>`
	}
	a, b, c, d := picture("a"), picture("b"), picture("c"), picture("d")
	for _, format := range []string{"<p>start</p>%<p>end</p>", "<p>start%end</p>", "<p>%</p>", "%"} {
		wrap := func(pics string) string { return strings.Replace(format, "%", pics, 1) }
		base := wrap(a + b)
		for _, tc := range []struct{ left, right, want string }{{b, a + b + c, b + c}, {c + b, a + d, c + d}} {
			for _, edits := range [][]taskTraceParagraphEdit{
				{{base, wrap(tc.left)}, {base, wrap(tc.right)}},
				{{base, wrap(tc.right)}, {base, wrap(tc.left)}},
			} {
				merged, ok := taskTraceMergeParagraphs(base, edits)
				require.True(t, ok)
				require.Equal(t, wrap(tc.want), merged)
				require.True(t, taskTraceParagraphDeltaAccepted(base, wrap(tc.left), merged))
				require.True(t, taskTraceParagraphDeltaAccepted(base, wrap(tc.right), merged))
			}
		}
		_, ok := taskTraceMergeParagraphs(base, []taskTraceParagraphEdit{{base, wrap(c + b)}, {base, wrap(d + b)}})
		require.False(t, ok)
	}
}

func TestTaskTraceOverlappingTitleGallery(t *testing.T) {
	picture := func(id string) string {
		return `<img src="tasktrace-team-attachment:` + strings.Repeat(id, 64) + `"/>`
	}
	a, b, c, d := picture("a"), picture("b"), picture("c"), picture("d")
	alt := "<p>" + strings.Replace(b, "<img ", `<img alt="other" `, 1) + "</p>"
	const title = "Photos"
	for _, tc := range []struct {
		name, base, shared, left, right, want string
	}{
		{"first overlap", "", a + c, a + c, a + b + c, a + b + c},
		{"published overlap", a, a + b + c, a + b + c, a + c + d, a + b + c + d},
		{"both unpublished", a, a, a + b + c, a + c + d, a + b + c + d},
		{"mixed markup", a, a + b + c, a + b + c, a + alt + d, a + b + c + d},
		{"subset", a, a + b + c + d, a + b + d, a + c + d, a + b + c + d},
	} {
		t.Run(tc.name, func(t *testing.T) {
			edits := []taskTraceParagraphEdit{
				{title + tc.base, title + tc.left},
				{title + tc.base, title + tc.right},
			}
			for range 2 {
				plan, ok := taskTracePlanTitle(title+tc.shared, edits)
				require.True(t, ok)
				require.False(t, plan.disputed)
				require.Equal(t, title+tc.want, plan.base)
				slices.Reverse(edits)
			}
		})
	}

	shared, reversed := title+a+b+c, title+a+c+alt
	plan, ok := taskTracePlanTitle(shared, []taskTraceParagraphEdit{{title + a, reversed}})
	require.True(t, ok)
	require.True(t, plan.disputed)
	require.True(t, plan.sharedChoice)
	require.Equal(t, shared, plan.base)
	require.Equal(t, []string{reversed}, plan.choices)

	// The newer writer appended C after B, the older writer placed C
	// before B. Count the existing prefix when checking for a reversal.
	_, ok = taskTraceMergeTitleGallery(a+b, []taskTraceParagraphEdit{
		{a, a + c + b}, {a + b, a + b + c},
	})
	require.False(t, ok)
}

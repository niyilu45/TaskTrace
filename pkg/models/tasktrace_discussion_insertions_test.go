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

func TestTaskTraceDiscussionSharedInsertions(t *testing.T) {
	paragraphs := func(labels string) string {
		return "<p>" + strings.Join(strings.Split(labels, ""), "</p><p>") + "</p>"
	}
	for _, tc := range []struct {
		name, base string
		branches   []string
		want       string
	}{
		{"append", "AB", []string{"ABC", "AXC"}, "AXC"},
		{"prepend", "AB", []string{"CAB", "CYB"}, "CYB"},
		{"middle", "AB", []string{"AXB", "YXB"}, "YXB"},
		{"both ends", "A", []string{"CAD", "CXD"}, "CXD"},
		{"several paragraphs", "AB", []string{"ABCD", "AXCD"}, "AXCD"},
		{"longer append", "AB", []string{"ABCD", "AXC"}, "AXCD"},
		{"longer replacement", "AB", []string{"ABC", "AXCD"}, "AXCD"},
		{"longer prepend", "AB", []string{"DCAB", "CYB"}, "DCYB"},
		{"longer first edit", "AB", []string{"CAB", "DCYB"}, "DCYB"},
		{"short suffix", "AB", []string{"ABDC", "AXC"}, "AXDC"},
		{"short prefix", "AB", []string{"CDAB", "CYB"}, "CDYB"},
		{"independent third edit", "AB", []string{"ABCD", "AXC", "YB"}, "YXCD"},
		{"third author", "AB", []string{"ABC", "AXC", "YB"}, "YXC"},
		{"keep deliberate repeat", "AB", []string{"ABC", "AXCC"}, "AXCC"},
		{"different gaps", "AB", []string{"CAB", "AXC"}, "CAXC"},
		{"already in original", "AB", []string{"ABA", "AXA"}, "AXAA"},
		{"no expansion", "AB", []string{"ABC", "AC"}, "ACC"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var bodies []string
			for _, branch := range tc.branches {
				bodies = append(bodies, paragraphs(branch))
			}
			for range 2 {
				require.Equal(t, paragraphs(tc.want), taskTraceCombineDiscussion(paragraphs(tc.base), bodies))
				require.Equal(t, paragraphs(tc.want), taskTraceMarkdownBranchBody(paragraphs(tc.base), bodies))
				slices.Reverse(bodies)
			}
		})
	}
}

func TestTaskTraceDiscussionInsertionAnchors(t *testing.T) {
	const base = "<p>Old</p>"
	const next = "<p>New</p>"
	for _, gap := range []string{"<p></p>", "<p><br/></p>", "<p>\u00a0</p>", "<h2>Heading</h2>"} {
		require.Equal(t, next+gap+gap, taskTraceCombineDiscussion(base, []string{base + gap, next + gap}))
	}
	const added = "<p>Added</p>"
	for _, other := range []string{base, added, "<p></p>", "<p><strong>Title</strong></p>"} {
		require.Nil(t, taskTraceInsertionEdge([]string{added, other}, []string{added}, map[string]int{base: 0}, false))
	}
	const formatted = "<p><strong>Shared</strong></p>"
	require.Equal(t, next+formatted, taskTraceCombineDiscussion(base, []string{base + formatted, next + formatted}))
	// Two different insertions at one boundary must not decide how to
	// split another writer's replacement.
	const other = "<p>Other</p>"
	require.Equal(t, next+formatted+formatted+other, taskTraceCombineDiscussion(base, []string{base + formatted, base + other, next + formatted}))
}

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
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTaskTraceApplyOrderChanges(t *testing.T) {
	ids := func(s string) []string { return strings.Split(s, "") }
	for _, tc := range []struct{ shared, before, after, want string }{
		{"abcedfg", "abcdefg", "bacdefg", "bacedfg"},
		{"bacdefg", "abcdefg", "abcedfg", "bacedfg"},
		{"abdc", "abcd", "bacd", "badc"},
		{"axbcde", "abcde", "bcdea", "bxcdea"},
		{"abcdq", "abcd", "abqcd", "abqcd"},
		{"bacde", "abcd", "abcde", "bacde"},
		{"acd", "abcd", "badc", "adc"},
		{"abcd", "abcd", "dcba", "dcba"},
		{"badc", "abcd", "abcd", "badc"},
		{"abcd", "", "bcda", "abcd"},
	} {
		got := taskTraceApplyOrderChanges(ids(tc.shared), ids(tc.before), ids(tc.after))
		require.Equal(t, ids(tc.want), got, "%+v", tc)
	}
}

func TestTaskTraceAdjacentOrderChanges(t *testing.T) {
	// Enumerate drags in two adjacent, disjoint ranges. Each range can
	// move up or down independently, in either publication order.
	original := strings.Split("abcdefg", "")
	move := func(ids []string, from, to int) []string {
		row := ids[from]
		return slices.Insert(slices.Delete(slices.Clone(ids), from, from+1), to, row)
	}
	for split := 2; split <= len(original)-2; split++ {
		for a := range split {
			for b := range split {
				for c := split; c < len(original); c++ {
					for d := split; d < len(original); d++ {
						left := move(original, a, b)
						right := move(original, c, d)
						want := move(left, c, d)
						require.Equal(t, want, taskTraceApplyOrderChanges(left, original, right))
						require.Equal(t, want, taskTraceApplyOrderChanges(right, original, left))
					}
				}
			}
		}
	}
}

func TestTaskTraceOrderAnchor(t *testing.T) {
	before := strings.Split("abcdef", "")
	for _, tc := range []struct{ id, next, side, neighbor string }{
		{"a", "bcadef", "A", "c"},
		{"d", "adbcfe", "B", "b"},
		{"b", "abdcfe", "", ""},
		{"a", "abcdef", "", ""},
		{"x", "abxcdef", "", ""},
		{"a", "bcdef", "", ""},
	} {
		side, neighbor := taskTraceOrderAnchor(before, strings.Split(tc.next, ""), tc.id)
		require.Equal(t, tc.side, side)
		require.Equal(t, tc.neighbor, neighbor)
	}
}

func TestTaskTraceUndoReorderWithOtherChanges(t *testing.T) {
	list := func(s string) taskTraceUndoList { return taskTraceUndoList{order: strings.Split(s, "")} }
	for _, tc := range []struct{ id, before, saved, current, want string }{
		{"b", "abcd", "bacd", "badc", "abdc"},
		{"a", "abcd", "bacd", "badc", "abdc"},
		{"b", "abcde", "acdeb", "acexb", "abcex"},
		{"d", "abcd", "dabc", "dxbc", "xbcd"},
		{"c", "abcd", "cabd", "bacd", ""},
		{"b", "abcd", "bacd", "bcd", ""},
		{"a", "abcd", "bacd", "bcd", ""},
	} {
		live := list(tc.current)
		err := live.undoReorder(tc.id, list(tc.before), list(tc.saved))
		if tc.want == "" {
			require.Error(t, err, "%+v", tc)
			require.Equal(t, list(tc.current).order, live.order)
			continue
		}
		require.NoError(t, err, "%+v", tc)
		require.Equal(t, list(tc.want).order, live.order, "%+v", tc)
	}
}

//nolint:gosmopolitan // Existing daily report headings are part of the legacy file format.
func TestTaskTraceUndoTransferLegacyItems(t *testing.T) {
	state := func(note, pending string) taskTraceUndoState {
		body := "<h3>每日进展 · 2026-12-10</h3><p>" + note + "</p><p><strong>遗留问题 / 下一步</strong></p><p>" + pending + "</p>"
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		return taskTraceUndoState{Parts: map[string][]taskTraceUndoRow{
			"legacy": {{"ID": json.RawMessage("1"), "TaskID": json.RawMessage("2"), "Comment": raw}},
		}}
	}
	snap := taskTraceUndoCapture{After: state("old", "")}
	require.NoError(t, snap.checkLegacyTransfer(state("new", ""), 2))
	require.NoError(t, snap.checkLegacyTransfer(state("old", "extra"), 1))
	require.Error(t, snap.checkLegacyTransfer(state("old", "extra"), 2))
	snap.After = state("old", "keep")
	require.NoError(t, snap.checkLegacyTransfer(state("new", "keep"), 2))
	require.Error(t, snap.checkLegacyTransfer(state("new", "replaced"), 2))
}

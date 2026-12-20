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
		got := taskTraceApplyOrderChanges(ids(tc.shared), ids(tc.before), ids(tc.after), nil)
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
						require.Equal(t, want, taskTraceApplyOrderChanges(left, original, right, nil))
						require.Equal(t, want, taskTraceApplyOrderChanges(right, original, left, nil))
					}
				}
			}
		}
	}
}

func TestTaskTraceRecordedOrderChanges(t *testing.T) {
	// Independent drags may cross the same rows or land on opposite
	// sides of one anchor. Publishing them in either order must agree.
	original := strings.Split("abcdef", "")
	type drag struct {
		row, anchor string
		after       bool
		order       []string
	}
	var moves []drag
	for i, row := range original {
		for j, anchor := range original {
			if i != j {
				order := taskTraceResumeOrder(slices.Clone(original), row, anchor, i < j)
				moves = append(moves, drag{row, anchor, i < j, order})
			}
		}
	}
	for _, a := range moves {
		for _, b := range moves {
			if a.row == b.row || a.anchor == b.row || b.anchor == a.row || (a.anchor == b.anchor && a.after == b.after) {
				continue
			}
			want := taskTraceResumeOrder(slices.Clone(a.order), b.row, b.anchor, b.after)
			left := taskTraceApplyOrderChanges(a.order, original, b.order, map[string]bool{b.row: true})
			right := taskTraceApplyOrderChanges(b.order, original, a.order, map[string]bool{a.row: true})
			require.Equal(t, want, left, "%+v then %+v", a, b)
			require.Equal(t, want, right, "%+v then %+v", b, a)
		}
	}

	// A crossed B, B crossed A back, and D was then moved independently.
	// The obsolete drag of A must not undo a peer inserting F before B.
	after := strings.Split("abdcef", "")
	crossed := taskTraceOrderCrossings(original, after)
	require.False(t, crossed["a"])
	require.True(t, crossed["d"])
	got := taskTraceApplyOrderChanges(strings.Split("afbcde", ""), original, after, map[string]bool{"a": crossed["a"], "d": crossed["d"]})
	require.Equal(t, "afbdce", strings.Join(got, ""))
	all := map[string]bool{"a": true, "b": true, "c": true, "d": true, "e": true, "f": true}
	got = taskTraceApplyOrderChanges(original, original, strings.Split("fedcba", ""), all)
	require.Equal(t, "fedcba", strings.Join(got, ""))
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
		{"d", "abcdef", "abdcef", "afbdce", "afbcde"},
		{"c", "abcdef", "abdcef", "afbdce", "afbcde"},
		{"c", "abcdef", "acbdef", "eacbdf", "eabcdf"},
		{"b", "abcdef", "bacdef", "fbacde", ""},
		{"d", "abcdef", "abdcef", "afbdcex", "afbcdex"},
		{"d", "abcdef", "abdcef", "abfdce", ""},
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

func TestTaskTraceOrderGrantPermutations(t *testing.T) {
	// One block of three pending rows can be released in six different
	// orders. In each step only the newly writable row may be published.
	for _, tc := range []struct{ grant, side, anchor, want string }{
		{"cba", "a", "d", "dabcef"},
		{"fed", "b", "a", "fedabc"},
	} {
		for _, grant := range []string{"012", "021", "102", "120", "201", "210"} {
			g := taskTraceOrderGrants{keys: map[string]string{}, held: map[string]bool{}}
			order := strings.Split("abcdef", "")
			for _, id := range order {
				digest := taskTraceTeamVersion(id)
				g.keys[digest[:24]], g.keys[digest[:19]] = id, id
			}
			for _, id := range strings.Split(tc.grant, "") {
				g.held[id] = true
				g.parked = append(g.parked, TaskTraceTeamSyncCheckpoint{
					ID:         taskTraceTeamVersion(id)[:24],
					Generation: strings.Repeat("0", 16) + tc.side + taskTraceTeamVersion(tc.anchor)[:19],
				})
			}
			for i := range len(grant) {
				id := string(tc.grant[grant[i]-'0'])
				delete(g.held, id)
				g.split()
				g.parked = slices.DeleteFunc(g.parked, func(row TaskTraceTeamSyncCheckpoint) bool {
					if g.item(row) != id {
						return false
					}
					order = taskTraceResumeOrder(order, id, g.keys[row.Generation[17:]], row.Generation[16] == 'a')
					return true
				})
			}
			require.Equal(t, tc.want, strings.Join(order, ""), "grant order %s", grant)
		}
	}
}

func TestTaskTracePendingOrderNeighbors(t *testing.T) {
	before := strings.Split("abcdef", "")
	n := taskTraceOrderNeighbors(before, map[string]bool{"b": true, "e": true})
	for _, tc := range []struct{ id, after, before string }{
		{"a", "bb", "bb"},
		{"c", "ab", "be"},
		{"d", "ab", "be"},
		{"f", "ae", "ae"},
	} {
		key := taskTraceTeamVersion(tc.id)[:19]
		for side, expected := range map[string]string{"a": tc.after, "b": tc.before} {
			require.Equal(t, expected[:1]+taskTraceTeamVersion(expected[1:])[:19], n[side+key])
		}
	}
	require.Empty(t, taskTraceOrderNeighbors(before, nil))
}

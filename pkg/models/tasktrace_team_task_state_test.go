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

func TestTaskTraceTeamTaskStateAgreement(t *testing.T) {
	old := TaskTraceTeamBase{Status: TaskStatusDoing, CompletionKnown: true, PercentDone: .2}
	// The default values of missing legacy fields must not count as this known state.
	shared := TaskTraceTeamBase{Status: TaskStatusTodo, CompletionKnown: true}
	writer := func(actor string, before TaskTraceTeamBase, status TaskStatus, percent float64) TaskTraceTeamSnapshot {
		return TaskTraceTeamSnapshot{
			Actor: actor, Base: map[string]TaskTraceTeamBase{"root": before},
			Tasks: []TaskTraceTeamTask{{
				NodeID: "root", Status: status, Done: status == TaskStatusDone, PercentDone: taskTraceCompletionPointer(percent),
			}},
		}
	}
	offline := writer("offline", old, TaskStatusDone, .75)
	direct := writer("direct", shared, TaskStatusDone, .75)
	for _, field := range []string{"status", "percent_done"} {
		t.Run(field, func(t *testing.T) {
			base := taskTraceTeamBaseValue(shared, field)
			expected := taskTraceTeamFieldValue(offline.Tasks[0], field)
			for _, peers := range [][]TaskTraceTeamSnapshot{{offline, direct}, {direct, offline}} {
				value, options, conflict := taskTraceTeamFindField(peers, "root", field, base, "")
				require.False(t, conflict)
				require.Empty(t, options)
				require.Equal(t, expected, value)
			}

			// A different live choice still needs review, even with two matching writers.
			other := writer("other", shared, TaskStatusHold, .4)
			_, options, conflict := taskTraceTeamFindField([]TaskTraceTeamSnapshot{offline, direct, other}, "root", field, base, "")
			require.True(t, conflict)
			var values []string
			for _, option := range options {
				values = append(values, option.Value)
			}
			require.Contains(t, values, expected)
			require.Contains(t, values, taskTraceTeamFieldValue(other.Tasks[0], field))

			// Neither a passive reader nor a legacy projection can confirm a stale edit.
			inferred := shared
			inferred.inferred = true
			absent := writer("absent", shared, TaskStatusDone, .75)
			absent.Base = nil
			legacy := writer("legacy", shared, "", .75)
			legacy.Tasks[0].Done = true
			legacy.Tasks[0].PercentDone = nil
			for _, peer := range []TaskTraceTeamSnapshot{
				writer("reader", shared, shared.Status, shared.PercentDone),
				writer("inferred", inferred, TaskStatusDone, .75),
				writer("missing", TaskTraceTeamBase{}, TaskStatusDone, .75),
				absent, legacy,
			} {
				_, options, conflict = taskTraceTeamFindField([]TaskTraceTeamSnapshot{offline, peer}, "root", field, base, "")
				require.True(t, conflict, peer.Actor)
				require.Len(t, options, 2, peer.Actor)
			}
		})
	}
}

func TestTaskTraceTeamTextAgreement(t *testing.T) {
	for _, field := range []string{"title", "description"} {
		t.Run(field, func(t *testing.T) {
			peer := func(name, before, value string, inferred bool) TaskTraceTeamSnapshot {
				return TaskTraceTeamSnapshot{
					Actor: name, Base: map[string]TaskTraceTeamBase{"root": {Title: before, Description: before, inferred: inferred}},
					Tasks: []TaskTraceTeamTask{{NodeID: "root", Title: value, Description: value}},
				}
			}
			old := peer("offline", "original", "chosen", false)
			current := peer("direct", "shared", "chosen", false)
			for _, pair := range [][]TaskTraceTeamSnapshot{{old, current}, {current, old}} {
				value, choices, conflict := taskTraceTeamFindField(pair, "root", field, "shared", "")
				require.False(t, conflict)
				require.Empty(t, choices)
				require.Equal(t, "chosen", value)
			}
			for _, other := range []TaskTraceTeamSnapshot{
				peer("legacy", "shared", "chosen", true),
				peer("offline2", "other", "chosen", false),
				peer("unchanged", "shared", "shared", false),
				peer("changed", "shared", "another", false),
			} {
				_, choices, conflict := taskTraceTeamFindField([]TaskTraceTeamSnapshot{old, other}, "root", field, "shared", "")
				require.True(t, conflict, other.Actor)
				require.GreaterOrEqual(t, len(choices), 2)
			}
		})
	}
}

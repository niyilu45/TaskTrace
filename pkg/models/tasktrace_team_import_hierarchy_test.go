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
	"time"

	"github.com/stretchr/testify/require"
)

func TestTaskTraceTeamMissingTaskPlanUsesOwnerHierarchy(t *testing.T) {
	at := time.Unix(100, 0)
	first := TaskTraceTeamTask{
		NodeID:     "first",
		ParentNode: "second",
		Title:      "Owner renamed first",
		Updated:    at.Add(time.Minute),
	}
	second := TaskTraceTeamTask{
		NodeID:     "second",
		ParentNode: "root",
		Title:      "Second",
		Updated:    at,
	}
	staleFirst := first
	staleFirst.ParentNode = "root"
	staleFirst.Updated = at
	editedSecond := second
	editedSecond.ParentNode = "first"
	editedSecond.Title = "Member renamed second"
	editedSecond.Updated = at.Add(time.Hour)
	fromOwner := TaskTraceTeamSnapshot{
		Actor:   "Alice",
		Updated: at.Add(time.Minute),
		Tasks:   []TaskTraceTeamTask{first, second},
	}
	fromMember := TaskTraceTeamSnapshot{
		Actor:   "bob",
		Updated: at.Add(time.Hour),
		Tasks: []TaskTraceTeamTask{
			staleFirst,
			editedSecond,
			{
				NodeID:     "new",
				ParentNode: "first",
			},
		},
	}
	binding := &TaskTraceTeamBinding{
		Owner:     `DOMAIN\alice`,
		NodeTasks: map[string]int64{"root": 1},
	}
	for _, snapshots := range [][]TaskTraceTeamSnapshot{
		{fromOwner, fromMember},
		{fromMember, fromOwner},
	} {
		plan, err := taskTraceTeamMissingTaskPlan(binding, snapshots)
		require.NoError(t, err)
		require.Len(t, plan, 3)
		require.Equal(t, "second", plan[0].NodeID)
		require.Equal(t, "root", plan[0].ParentNode)
		require.Equal(t, editedSecond.Title, plan[0].Title)
		require.Equal(t, first, plan[1])
		require.Equal(t, "first", plan[2].ParentNode)
		require.Equal(t, "new", plan[2].NodeID)
	}
}

func TestTaskTraceTeamMissingTaskPlanUsesLatestLayoutPerActor(t *testing.T) {
	// A newer layout does not imply that its task text is newer.
	at := time.Unix(100, 0)
	moved := TaskTraceTeamTask{
		NodeID:     "moved",
		ParentNode: "root",
		Updated:    at,
	}
	edited := moved
	edited.Title = "Keep"
	edited.Updated = at.Add(time.Minute)
	edited.ParentNode = "previous"
	older := TaskTraceTeamSnapshot{
		Actor:    "alice",
		DeviceID: "laptop",
		Tasks:    []TaskTraceTeamTask{edited},
		Updated:  at.Add(time.Minute),
	}
	latest := TaskTraceTeamSnapshot{
		Actor:    "alice",
		DeviceID: "desktop",
		Tasks:    []TaskTraceTeamTask{moved},
		Updated:  at.Add(time.Hour),
	}
	binding := &TaskTraceTeamBinding{
		Owner: "alice",
		NodeTasks: map[string]int64{
			"root":     1,
			"previous": 2,
		},
	}
	raw := []TaskTraceTeamSnapshot{latest, older}
	check := func(inputs []TaskTraceTeamSnapshot) {
		t.Helper()
		plan, err := taskTraceTeamMissingTaskPlan(binding, inputs)
		require.NoError(t, err)
		require.Len(t, plan, 1)
		require.Equal(t, "root", plan[0].ParentNode)
		require.Equal(t, edited.Title, plan[0].Title)
	}
	check(raw)
	check(taskTraceTeamLatestActorSnapshots(raw))
}

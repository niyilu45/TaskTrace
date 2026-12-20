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

func TestTaskTraceTeamDirectMoveAfterIntermediateDecision(t *testing.T) {
	const (
		field   = "outstanding:entry"
		checked = ` data-done="true" data-completed-at="2026-12-12T11:00:00Z" data-progress="60"`
	)
	list := func(note, state string) string {
		return `<ul><li data-id="entry"` + state + `>Task<aside data-tasktrace-outstanding-note="true" hidden><p>` + note + `</p></aside></li></ul>`
	}
	initial := TaskTraceTeamBase{Outstanding: list("Initial", ` data-progress="0"`)}
	chosen := TaskTraceTeamBase{Outstanding: list("Chosen", ` data-progress="0"`)}
	manifest := &TaskTraceTeamManifest{
		Owner: "alice",
		Base:  map[string]TaskTraceTeamBase{"end": chosen},
		ItemRoutes: map[string]taskTraceItemRoute{
			"child/outstanding/entry": {
				From: "child",
				To:   "end",
				Item: "entry",
			},
			"root/outstanding/entry": {
				From: "root",
				To:   "end",
				Item: "entry",
			},
		},
	}
	for _, note := range []string{"Initial", "Fresh"} {
		t.Run(note, func(t *testing.T) {
			// The decision was replayed on the child. This device only saw
			// the original at root when it moved the item directly to end.
			for _, removed := range [][]string{nil, {"entry"}} {
				snapshot := TaskTraceTeamSnapshot{
					Actor: "alice",
					Base: map[string]TaskTraceTeamBase{
						"root":  initial,
						"child": chosen,
						"end":   {},
					},
					Tasks: []TaskTraceTeamTask{
						{
							NodeID:      "child",
							Outstanding: chosen.Outstanding,
						},
						{
							NodeID:       "root",
							RemovedItems: removed,
						},
						{
							NodeID:      "end",
							Outstanding: list(note, checked),
						},
					},
				}
				taskTraceProjectItemRoutes(&snapshot, manifest)
				tasks := taskTraceTeamTaskMap(snapshot)
				for _, retired := range []string{"root", "child"} {
					require.Empty(t, taskTraceTeamFieldValue(tasks[retired], field))
					require.Empty(t, taskTraceTeamBaseValue(snapshot.Base[retired], field))
				}
				require.Equal(t, taskTraceTeamBaseValue(initial, field), taskTraceTeamBaseValue(snapshot.Base["end"], field))
				value, options, conflict := taskTraceTeamFindMergeField([]TaskTraceTeamSnapshot{snapshot}, manifest,
					"end", field, taskTraceTeamBaseValue(chosen, field), "", tasks["end"])
				require.Equal(t, note == "Fresh", conflict)
				require.Contains(t, value, "Chosen")
				require.Contains(t, value, checked)
				if conflict {
					require.Len(t, options, 2)
					var notes []string
					for _, option := range options {
						require.Contains(t, option.Value, checked)
						notes = append(notes, parseTeamItemParts(option.Value).fields[itemNote])
					}
					require.ElementsMatch(t, []string{"<p>Chosen</p>", "<p>Fresh</p>"}, notes)
				}
			}
		})
	}
}

func TestTaskTraceTeamPrioritiesFollowImportedMoves(t *testing.T) {
	const list = `<ul><li data-id="held">Waiting</li><li data-id="other">Ready</li></ul>`
	manifest := &TaskTraceTeamManifest{
		ItemRoutes: map[string]taskTraceItemRoute{
			"root/outstanding/held":  {From: "root", To: "child", Item: "held"},
			"root/outstanding/other": {From: "root", To: "child", Item: "other"},
		},
	}
	binding := &TaskTraceTeamBinding{
		Base:                  map[string]TaskTraceTeamBase{"root": {Outstanding: list}},
		OutstandingPriorities: map[string]int{"root:held": 0, "root:other": 3},
	}
	current := TaskTraceTeamSnapshot{Tasks: []TaskTraceTeamTask{{NodeID: "root", Outstanding: list}}}

	// Neither list can be updated while both tasks are retained.
	taskTraceRouteLocalPriorities(binding, manifest, current, nil, map[string]bool{"root": true, "child": true})
	require.Equal(t, map[string]int{"root:held": 0, "root:other": 3}, binding.OutstandingPriorities)

	// Once only one item is held, its sibling can move immediately.
	held := taskTraceHeldItems{"root": {local: map[string]string{"held": "Local edit"}}}
	taskTraceRouteLocalPriorities(binding, manifest, current, held, nil)
	require.Equal(t, map[string]int{"root:held": 0, "child:other": 3}, binding.OutstandingPriorities)

	// An updated personal priority should follow the item on regrant.
	binding.OutstandingPriorities["root:held"] = 1
	taskTraceRouteLocalPriorities(binding, manifest, current, nil, nil)
	require.Equal(t, map[string]int{"child:held": 1, "child:other": 3}, binding.OutstandingPriorities)
}

func TestTaskTraceTeamPrioritiesWaitForDestination(t *testing.T) {
	const list = `<ul><li data-id="entry">Waiting</li></ul>`
	for _, destination := range []string{"child", "root", "next"} {
		t.Run(destination, func(t *testing.T) {
			binding := &TaskTraceTeamBinding{
				Base:                  map[string]TaskTraceTeamBase{"root": {Outstanding: list}},
				OutstandingPriorities: map[string]int{"root:entry": 0, "root:unrelated": 3},
			}
			manifest := &TaskTraceTeamManifest{ItemRoutes: map[string]taskTraceItemRoute{
				"root/outstanding/entry":     {From: "root", To: "child", Item: "entry"},
				"root/outstanding/unrelated": {From: "root", To: "child", Item: "unrelated"},
			}}
			pending := map[string]bool{"child": true}
			taskTraceRouteLocalPriorities(binding, manifest, TaskTraceTeamSnapshot{}, nil, pending)
			// The source is now empty but the child could not be imported.
			binding.Base = map[string]TaskTraceTeamBase{}
			taskTraceRouteLocalPriorities(binding, manifest, TaskTraceTeamSnapshot{}, nil, pending)
			require.Equal(t, map[string]bool{"root:entry": true}, binding.DeferredPriorities)

			if destination == "root" {
				delete(manifest.ItemRoutes, "root/outstanding/entry")
			} else {
				manifest.ItemRoutes["root/outstanding/entry"] = taskTraceItemRoute{From: "root", To: destination, Item: "entry"}
			}
			if destination != "child" {
				manifest.ItemRoutes["child/outstanding/entry"] = taskTraceItemRoute{From: "child", To: destination, Item: "entry"}
			}
			taskTraceRouteLocalPriorities(binding, manifest, TaskTraceTeamSnapshot{}, nil, nil)
			require.Empty(t, binding.DeferredPriorities)
			require.Equal(t, map[string]int{destination + ":entry": 0, "root:unrelated": 3}, binding.OutstandingPriorities)
		})
	}
}

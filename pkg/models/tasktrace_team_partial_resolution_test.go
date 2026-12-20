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

func TestTaskTraceTeamRetireReviewedConflicts(t *testing.T) {
	const key = "root:title"
	snapshot := func(value string) TaskTraceTeamSnapshot {
		return TaskTraceTeamSnapshot{
			ShareID:  "share",
			Actor:    "member",
			DeviceID: "device",
			Base:     map[string]TaskTraceTeamBase{"root": {Title: "Original"}},
			Tasks: []TaskTraceTeamTask{{
				NodeID: "root",
				Title:  value,
			}},
		}
	}
	previous := snapshot("Selected")
	manifest := &TaskTraceTeamManifest{Owner: previous.Actor}
	decision := taskTraceTeamResolutionRecord{
		ID:       "decision",
		NodeID:   "root",
		Field:    "title",
		Value:    "Selected",
		Compared: []string{taskTraceTeamVersion("Selected"), taskTraceTeamVersion("Other")},
	}
	decision.rememberReviewedDevices(taskTraceTeamResolutionRecord{}, []TaskTraceTeamSnapshot{previous})
	records := map[string]taskTraceTeamResolutionRecord{key: decision}
	newBinding := func() *TaskTraceTeamBinding {
		return &TaskTraceTeamBinding{
			ShareID:          previous.ShareID,
			LastSnapshotHash: taskTraceTeamSnapshotHash(previous),
			Base:             taskTraceTeamCopyBase(previous.Base),
			Conflicts: []TaskTraceTeamConflict{
				{
					ID:     "one",
					NodeID: "root",
					Field:  "title",
				},
				{
					ID:     "two",
					NodeID: "root",
					Field:  "status",
				},
			},
			ConflictVersions: map[string][]string{
				"one": decision.Compared,
				"two": {taskTraceTeamVersion("hold")},
			},
		}
	}

	t.Run("keep other rows and defer acknowledgement until import", func(t *testing.T) {
		binding := newBinding()
		binding.retireResolvedConflicts(records, &previous, previous, []TaskTraceTeamSnapshot{previous}, manifest)
		require.Len(t, binding.Conflicts, 1)
		require.Equal(t, "two", binding.Conflicts[0].ID)
		require.Contains(t, binding.ConflictVersions, "two")
		require.NotContains(t, binding.ConflictVersions, "one")
		require.Empty(t, binding.ResolutionAcks)
	})
	t.Run("reverting after a different decision retired the row", func(t *testing.T) {
		binding := newBinding()
		binding.Conflicts = nil
		binding.retireResolvedConflicts(records, &previous, snapshot("Original"), nil, manifest)
		require.Equal(t, "Selected", binding.Base["root"].Title)
		require.Empty(t, binding.ResolutionAcks)
	})
	t.Run("do not advance a hidden or stale baseline", func(t *testing.T) {
		binding := newBinding()
		binding.Conflicts = nil
		binding.retireResolvedConflicts(records, &previous, snapshot("Original"), nil, &TaskTraceTeamManifest{})
		require.Equal(t, "Original", binding.Base["root"].Title)
		binding.LastSnapshotHash = "different"
		binding.retireResolvedConflicts(records, &previous, snapshot("Original"), nil, manifest)
		require.Equal(t, "Original", binding.Base["root"].Title)
	})
	t.Run("new local edit after publication", func(t *testing.T) {
		binding := newBinding()
		binding.retireResolvedConflicts(records, &previous, snapshot("Original"), nil, manifest)
		require.Len(t, binding.Conflicts, 2)
		require.Equal(t, "Selected", binding.Base["root"].Title)
	})
	t.Run("another member has since edited the field", func(t *testing.T) {
		binding := newBinding()
		third := snapshot("Late edit")
		third.Actor = "third"
		binding.retireResolvedConflicts(records, &previous, previous, []TaskTraceTeamSnapshot{third}, manifest)
		require.Len(t, binding.Conflicts, 2)
		require.Contains(t, binding.ConflictVersions, "one")
	})
	t.Run("stale or incomplete receipt", func(t *testing.T) {
		binding := newBinding()
		binding.ConflictVersions["one"] = []string{taskTraceTeamVersion("Another review")}
		binding.retireResolvedConflicts(records, &previous, previous, nil, manifest)
		require.Len(t, binding.Conflicts, 2)
		binding = newBinding()
		binding.ResolutionAcks = map[string]string{key: decision.ID}
		binding.retireResolvedConflicts(records, &previous, previous, nil, manifest)
		require.Len(t, binding.Conflicts, 2)
	})
}

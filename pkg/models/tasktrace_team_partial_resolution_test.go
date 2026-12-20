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
	t.Run("retire only the revalidated dialog without swallowing a later edit", func(t *testing.T) {
		original := newBinding()
		earlier := []string{taskTraceTeamVersion("Earlier")}
		current := decision
		current.PriorReview = original.Conflicts[0].reviewReceipt(earlier)
		updated := map[string]taskTraceTeamResolutionRecord{key: current}
		for _, tc := range []struct {
			name, id, local string
			versions        []string
			want            int
		}{
			{"exact prior review", "one", "Selected", earlier, 1},
			{"different conflict", "another", "Selected", earlier, 2},
			{"different versions", "one", "Selected", []string{"unseen"}, 2},
			{"legacy", "one", "Selected", nil, 2},
			{"pending local edit", "one", "New", earlier, 2},
		} {
			t.Run(tc.name, func(t *testing.T) {
				binding := newBinding()
				binding.Conflicts[0].ID = tc.id
				binding.ConflictVersions[tc.id] = tc.versions
				binding.retireResolvedConflicts(updated, &previous, snapshot(tc.local), []TaskTraceTeamSnapshot{previous}, manifest)
				require.Len(t, binding.Conflicts, tc.want)
				require.Empty(t, binding.ResolutionAcks)
			})
		}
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

func TestTaskTraceOfflineUndoAfterSuccessiveDecisions(t *testing.T) {
	const node, field = "root", "title"
	published := TaskTraceTeamSnapshot{
		Actor: "writer", DeviceID: "offline",
		Base:  map[string]TaskTraceTeamBase{node: {Title: "Initial"}},
		Tasks: []TaskTraceTeamTask{{NodeID: node, Title: "Selected"}},
	}
	first := taskTraceTeamResolutionRecord{
		ID: "first", NodeID: node, Field: field, Value: "Selected",
		Compared: []string{taskTraceTeamVersion("Selected"), taskTraceTeamVersion("First alternative")},
	}
	raw := []TaskTraceTeamSnapshot{published}
	first.rememberReviewedDevices(taskTraceTeamResolutionRecord{}, raw)
	manifest := &TaskTraceTeamManifest{AcceptedFields: map[string]string{}}
	require.True(t, taskTraceTeamRememberAcceptedField(manifest, raw, node, field, "Selected"))
	current := taskTraceTeamAcknowledgeSnapshots(raw, manifest)
	require.Equal(t, "Selected", current[0].Base[node].Title)
	second := taskTraceTeamResolutionRecord{
		ID: "second", NodeID: node, Field: field, Value: "Later",
		Compared: []string{taskTraceTeamVersion("Later"), taskTraceTeamVersion("Second alternative")},
	}
	second.rememberReviewedDevices(first, first.reviewSources(current, raw))
	require.Equal(t, first.ReviewedDevices, second.ReviewedDevices)
	require.Equal(t, "Selected", current[0].Base[node].Title, "comparison must not mutate the live view")
	binding := &TaskTraceTeamBinding{Base: taskTraceTeamCopyBase(published.Base)}
	require.False(t, second.pendingContentEdit(binding, &published, published, manifest.AcceptedFields))
	undo := published
	undo.Tasks = []TaskTraceTeamTask{{NodeID: node, Title: "Initial"}}
	require.True(t, second.pendingContentEdit(binding, &published, undo, manifest.AcceptedFields))
	require.Equal(t, "Selected", binding.Base[node].Title)

	// A changed publication no longer matches that receipt. A writer that
	// already imported the first choice uses the filtered view as usual.
	changed := []TaskTraceTeamSnapshot{undo}
	second.rememberReviewedDevices(first, first.reviewSources(current, changed))
	require.Empty(t, second.ReviewedDevices)
	current[0].ResolutionAcks = map[string]string{"root:title": first.ID}
	require.Equal(t, current, first.reviewSources(current, raw))
}

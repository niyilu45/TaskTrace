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
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTaskTraceTeamNoticeForwardedEdit(t *testing.T) {
	state := taskTraceTeamState{Bindings: []TaskTraceTeamBinding{
		{ShareID: "child", NodeTasks: map[string]int64{"root": 11}},
		{ShareID: "parent", Notify: true, LastSnapshotHash: "baseline", NodeTasks: map[string]int64{"nested": 11, "root": 22}},
		{ShareID: "unrelated", Notify: true, LastSnapshotHash: "baseline", NodeTasks: map[string]int64{"nested": 33}},
	}}
	snapshot := func(node, text string, version uint64) TaskTraceTeamSnapshot {
		return TaskTraceTeamSnapshot{
			DeviceID: "local",
			Tasks: []TaskTraceTeamTask{{NodeID: node, Comments: []TaskTraceTeamComment{
				{ID: "discussion", Author: "bob", Body: text, Edits: taskTraceDiscussionEdits{"local": version}},
				{ID: "other", Author: "alice", Body: "unchanged"},
			}}},
		}
	}
	local := snapshot("root", "before", 0)
	final := snapshot("root", "imported", 0)
	state.trackImportedNotices(&state.Bindings[0], local, final, map[string]bool{"root": true})
	require.Empty(t, state.Bindings[1].ImportedNotices)
	state.trackImportedNotices(&state.Bindings[0], local, final, nil)
	require.Empty(t, state.Bindings[0].ImportedNotices)
	require.Empty(t, state.Bindings[2].ImportedNotices)
	recipient := &state.Bindings[1]
	require.Len(t, recipient.ImportedNotices["nested"], 1)
	original, err := json.Marshal(recipient)
	require.NoError(t, err)

	previous := snapshot("nested", "before", 0)
	current := snapshot("nested", "imported", 1)
	current.Tasks[0].Comments[1].Body = "local edit"
	changes := recipient.noticeChanges(&previous, current, "alice")
	require.Len(t, changes, 1)
	require.Equal(t, "other", changes[0].Comment.ID)
	recipient.consumeImportedNotices(current, map[string]bool{"nested": true})
	require.NotEmpty(t, recipient.ImportedNotices)
	recipient.consumeImportedNotices(current, nil)
	require.Empty(t, recipient.ImportedNotices)

	// Restart or roll back to the pre-sync journal. A real correction to
	// the same discussion before retry must still reach the other members.
	var recovered TaskTraceTeamBinding
	require.NoError(t, json.Unmarshal(original, &recovered))
	require.Len(t, recovered.noticeChanges(&previous, current, "alice"), 1)
	current.Tasks[0].Comments[0].Body = "corrected locally"
	require.Len(t, recovered.noticeChanges(&previous, current, "alice"), 2)

	state.trackImportedNotices(&state.Bindings[0], final, final, nil)
	require.Empty(t, recipient.ImportedNotices, "idle sync must not recreate receipts")
}

func TestTaskTraceTeamNoticeRecoveryAfterNewImport(t *testing.T) {
	prior := TaskTraceTeamBinding{
		NodeTasks: map[string]int64{"current": 1, "changed": 2},
		ImportedNotices: map[string]map[string]string{
			"current": {"old": "keep", "edited": "older"},
		},
	}
	current := TaskTraceTeamBinding{
		NodeTasks: map[string]int64{"current": 1, "changed": 3},
		ImportedNotices: map[string]map[string]string{
			"current": {"new": "imported", "edited": "newer"},
			"changed": {"new": "another-task"},
		},
	}
	prior.restoreImportedNotices(&current)
	require.Equal(t, map[string]map[string]string{
		"current": {"old": "keep", "new": "imported", "edited": "newer"},
	}, prior.ImportedNotices)
}

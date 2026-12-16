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

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/user"
	"github.com/stretchr/testify/require"
	"xorm.io/xorm"
)

func TestTaskTraceOutstandingUndoScope(t *testing.T) {
	for _, tt := range []struct {
		name   string
		shared int64
	}{
		{"private transfer", 0},
		{"shared to private", 1},
		{"private to shared", 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db.LoadAndAssertFixtures(t)
			t.Setenv("TASKTRACE_DATA_ROOT", t.TempDir())
			repository := t.TempDir()
			t.Setenv("TASKTRACE_TEAM_ROOT", repository)
			actor := &user.User{ID: 1, Username: "user1"}
			taskTraceSeedList(t, 1, taskTraceOutstandingItem{"a", "private note", ""})
			taskTraceSeedList(t, 2, taskTraceOutstandingItem{"b", "B", ""})
			binding := func(id int64) TaskTraceTeamBinding {
				return TaskTraceTeamBinding{
					ShareID:    "share",
					Repository: repository,
					Secret:     "fixture-secret",
					RootTaskID: id,
					NodeTasks:  map[string]int64{"root": id},
					Owner:      actor.Username,
					Members:    []string{actor.Username, "user2"},
				}
			}
			save := func(bindings ...TaskTraceTeamBinding) {
				t.Helper()
				require.NoError(t, taskTraceTeamSaveState(taskTraceTeamState{
					Schema:   taskTraceTeamSchema,
					Bindings: bindings,
				}))
			}
			if tt.shared != 0 {
				save(binding(tt.shared))
			}
			var payload string
			taskTraceUndoSnapshotDirect(t, func(s *xorm.Session) {
				move := &TaskTraceOutstandingMove{
					TaskID:       1,
					TargetTaskID: 2,
					ItemID:       "a",
					ConfirmShare: tt.shared != 0,
				}
				can, err := move.CanCreate(s, actor)
				require.NoError(t, err)
				require.True(t, can)
				before, supported, err := captureTaskTraceUndo(s, actor, "create", move)
				require.NoError(t, err)
				require.True(t, supported)
				require.NoError(t, move.Create(s, actor))
				payload, _, _, _, err = finishTaskTraceUndo(s, actor, "create", move, before)
				require.NoError(t, err)
			})
			var snap taskTraceUndoCapture
			require.NoError(t, json.Unmarshal([]byte(payload), &snap))
			require.Len(t, snap.MoveScope, 64)
			require.NotContains(t, payload, "fixture-secret")
			snap.MoveScope = ""
			legacy, err := json.Marshal(snap)
			require.NoError(t, err)
			refuse := func(record string) {
				t.Helper()
				require.ErrorAs(t, taskTraceUndoSnapshotApply(record, actor), new(ErrTaskTraceUndoConflict))
				require.Empty(t, taskTraceReadList(t, 1).items)
				require.Equal(t, []string{"b", "a"}, taskTraceIDs(taskTraceReadList(t, 2)))
			}
			if tt.shared == 0 {
				save(binding(1))
				refuse(payload)
				refuse(string(legacy))
				both := binding(1)
				both.NodeTasks["child"] = 2
				save(both)
				refuse(payload)
				save()
				payload = string(legacy) // Existing local-only undo records still work.
			} else {
				refuse(string(legacy))
				save()
				refuse(payload)
				save(binding(3 - tt.shared)) // The same share now covers the opposite side.
				refuse(payload)
				changed := binding(tt.shared)
				changed.Repository = t.TempDir()
				save(changed)
				refuse(payload)
				changed = binding(tt.shared)
				changed.Members = append(changed.Members, "new-viewer")
				save(changed)
				refuse(payload)
				same := binding(tt.shared)
				same.Members = []string{"USER2", "user1"}
				save(same)
			}
			require.NoError(t, taskTraceUndoSnapshotApply(payload, actor))
			require.Equal(t, []string{"a"}, taskTraceIDs(taskTraceReadList(t, 1)))
			require.Equal(t, []string{"b"}, taskTraceIDs(taskTraceReadList(t, 2)))
		})
	}
}

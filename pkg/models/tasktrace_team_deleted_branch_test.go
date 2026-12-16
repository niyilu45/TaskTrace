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
	"xorm.io/xorm"
)

func TestTaskTraceTeamDeletedBranchConcurrentChild(t *testing.T) {
	for _, tc := range []struct {
		parent string
		first  int
	}{{"child", 0}, {"child", 1}, {"root", 0}} {
		name := []string{"owner first", "member first"}[tc.first]
		t.Run(tc.parent+"/"+name, func(t *testing.T) {
			peers := taskTraceLifecyclePeers(t)
			owner, member := peers[0], peers[1]
			member.activate(t)
			state, err := taskTraceTeamLoadState()
			require.NoError(t, err)
			state.Bindings[0].Notify = true
			require.NoError(t, taskTraceTeamSaveState(state))
			sub := &Task{ProjectID: member.binding.ProjectID, ParentTaskID: member.binding.NodeTasks[tc.parent], Title: "Concurrent child"}
			member.edit(t, func(s *xorm.Session) {
				require.NoError(t, sub.Create(s, member.actor))
				require.NoError(t, (&TaskComment{TaskID: sub.ID, Comment: "New child progress"}).Create(s, member.actor))
			})
			var undo string
			owner.edit(t, func(s *xorm.Session) {
				undo = taskTraceHideForUndo(t, s, owner, owner.binding.NodeTasks[tc.parent])
			})
			for range 2 {
				peers[tc.first].sync(t)
				peers[1-tc.first].sync(t)
			}
			node := taskTraceTeamNodeForTask(&member.binding, sub.ID)
			require.NotEmpty(t, node)
			require.NotContains(t, owner.binding.NodeTasks, node, "a detached child would invalidate the owner's undo")
			require.NotContains(t, member.binding.TaskStates, node, "the ancestor deletion must not permanently delete a concurrent child")
			member.edit(t, func(s *xorm.Session) {
				row, err := GetTaskByIDSimple(s, sub.ID)
				require.NoError(t, err)
				require.NotZero(t, row.TaskTraceHiddenBy)
				snapshot, err := taskTraceTeamBuildSnapshot(s, &member.binding, member.actor.Username, member.actor.Username)
				require.NoError(t, err)
				require.NotContains(t, taskTraceTeamTaskMap(snapshot), node)
			})
			owner.edit(t, func(s *xorm.Session) {
				if tc.first == 0 {
					// The member received the deletion before publishing the edit.
					require.Empty(t, taskTraceTeamNotifications(s, &owner.binding, owner.actor.Username))
				}
				_, err := restoreTaskTraceUndo(s, owner.actor, undo)
				require.NoError(t, err)
			})
			for range 2 {
				owner.sync(t)
				member.sync(t)
			}
			owner.edit(t, func(s *xorm.Session) {
				notices := taskTraceTeamNotifications(s, &owner.binding, owner.actor.Username)
				require.Len(t, notices, 1)
				require.Equal(t, owner.binding.NodeTasks[node], notices[0].TaskID)
			})
			for _, peer := range peers {
				peer.edit(t, func(s *xorm.Session) {
					id := peer.binding.NodeTasks[node]
					row, err := GetTaskByIDSimple(s, id)
					require.NoError(t, err)
					require.Equal(t, sub.Title, row.Title)
					require.Zero(t, row.TaskTraceHiddenBy)
					linked, err := s.Where("task_id = ? AND relation_kind = ? AND other_task_id = ?", id, RelationKindParenttask, peer.binding.NodeTasks[tc.parent]).Exist(&TaskRelation{})
					require.NoError(t, err)
					require.True(t, linked)
					count, err := s.Where("task_id = ? AND comment LIKE ?", id, "%New child progress%").Count(&TaskComment{})
					require.NoError(t, err)
					require.EqualValues(t, 1, count)
				})
			}
		})
	}
}

func TestTaskTraceTeamDeletedBranchConcurrentTitle(t *testing.T) {
	for _, tc := range []struct {
		name  string
		both  bool
		first int
	}{{"owner first", false, 0}, {"member first", false, 1}, {"both edit", true, 0}, {"both edit member first", true, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			peers := taskTraceLifecyclePeers(t)
			owner, member := peers[0], peers[1]
			rename := func(peer *taskTraceSyncPeer, title string) {
				peer.edit(t, func(s *xorm.Session) {
					require.NoError(t, taskTraceTeamApplyTaskFields(s, peer.actor, peer.binding.NodeTasks["child"], title, "", false, TaskStatusTodo))
				})
			}
			rename(member, "Member edit")
			if tc.both {
				rename(owner, "Owner edit")
			}
			var undo string
			owner.edit(t, func(s *xorm.Session) {
				undo = taskTraceHideForUndo(t, s, owner, owner.binding.NodeTasks["child"])
			})
			for range 2 {
				peers[tc.first].sync(t)
				peers[1-tc.first].sync(t)
			}
			owner.edit(t, func(s *xorm.Session) {
				_, err := restoreTaskTraceUndo(s, owner.actor, undo)
				require.NoError(t, err)
			})
			// The first sync replays the undo. The other peer submits the
			// original pending edit and both then see the same choice(s).
			for pass := range 3 {
				for _, peer := range peers {
					peer.edit(t, func(s *xorm.Session) {
						status, err := TaskTraceTeamSync(s, peer.actor)
						require.NoError(t, err)
						require.Len(t, status.Bindings, 1)
						require.Empty(t, status.Bindings[0].LastError)
						if !tc.both {
							require.Empty(t, status.Conflicts)
						} else if pass > 0 {
							require.Len(t, status.Conflicts, 1)
							conflict := status.Conflicts[0]
							require.Equal(t, "title", conflict.Field)
							require.Len(t, conflict.Options, 2)
							require.ElementsMatch(t, []string{"Owner edit", "Member edit"}, []string{conflict.Options[0].Value, conflict.Options[1].Value})
						}
					})
				}
			}
			for _, peer := range peers {
				peer.edit(t, func(s *xorm.Session) {
					row, err := GetTaskByIDSimple(s, peer.binding.NodeTasks["child"])
					require.NoError(t, err)
					if tc.both && peer == owner {
						require.Equal(t, "Owner edit", row.Title)
					} else {
						require.Equal(t, "Member edit", row.Title)
					}
				})
			}
		})
	}
}

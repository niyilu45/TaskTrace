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
	"path/filepath"
	"testing"
	"time"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/user"
	"github.com/stretchr/testify/require"
	"xorm.io/xorm"
)

func TestTaskTraceTeamCommentSyncPreservesEventTime(t *testing.T) {
	db.LoadAndAssertFixtures(t)
	actor := &user.User{ID: 1, Username: "user1"}
	s := db.NewSession()
	t.Cleanup(func() { _ = s.Close() })
	root := &Task{Title: "Comment synchronization", ProjectID: 1}
	require.NoError(t, root.Create(s, actor))
	binding := &TaskTraceTeamBinding{ShareID: "comment-sync"}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	original := &TaskComment{TaskID: root.ID, Comment: taskTraceTeamAddMarker("<p>first</p>", "daily", "user2"), Created: start, Updated: start}
	require.NoError(t, original.CreateWithTimestamps(s, actor))
	for index, body := range []string{"<p>second</p>", "<p>third</p>"} {
		event := TaskTraceTeamComment{ID: "daily", Body: body, Author: "user2", Created: start, Updated: start.Add(time.Duration(index+1) * time.Second)}
		require.NoError(t, taskTraceTeamMergeComments(s, actor, binding, "root", "user1", root.ID, []TaskTraceTeamComment{event}))
		stored := &TaskComment{}
		found, err := s.ID(original.ID).Get(stored)
		require.NoError(t, err)
		require.True(t, found)
		require.Contains(t, stored.Comment, body)
		require.True(t, stored.Updated.Equal(event.Updated), "importing a remote update must not replace its event time with the receiver clock: %s != %s", stored.Updated, event.Updated)
	}
}

func TestTaskTraceTeamCommentSyncConvergesTimestampTies(t *testing.T) {
	db.LoadAndAssertFixtures(t)
	actor := &user.User{ID: 1, Username: "user1"}
	s := db.NewSession()
	t.Cleanup(func() { _ = s.Close() })
	root := &Task{Title: "Same second update", ProjectID: 1}
	require.NoError(t, root.Create(s, actor))
	stamp := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	body := taskTraceTeamAddMarker("<p>a</p>", "daily", "user2")
	original := &TaskComment{TaskID: root.ID, Comment: body, Created: stamp, Updated: stamp}
	require.NoError(t, original.CreateWithTimestamps(s, actor))
	candidate := TaskTraceTeamComment{ID: "daily", Body: taskTraceTeamAddMarker("<p>z</p>", "daily", "user2"), Author: "user2", Created: stamp, Updated: stamp}
	current := TaskTraceTeamComment{ID: "daily", Body: body, Author: "user2", Created: stamp, Updated: stamp}
	require.True(t, taskTraceTeamCommentEventSupersedes(candidate, current))
	require.NoError(t, taskTraceTeamMergeComments(s, actor, &TaskTraceTeamBinding{}, "root", "user1", root.ID, []TaskTraceTeamComment{candidate}))
	stored := &TaskComment{}
	_, err := s.ID(original.ID).Get(stored)
	require.NoError(t, err)
	require.Equal(t, candidate.Body, stored.Comment)
}

func TestTaskTraceTeamCommentSyncSameBodyKeepsNewerEvent(t *testing.T) {
	db.LoadAndAssertFixtures(t)
	actor := &user.User{ID: 1, Username: "user1"}
	s := db.NewSession()
	t.Cleanup(func() { _ = s.Close() })
	root := &Task{Title: "Restored same body", ProjectID: 1}
	require.NoError(t, root.Create(s, actor))
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	body := taskTraceTeamAddMarker("<p>same body</p>", "daily", "user2")
	original := &TaskComment{TaskID: root.ID, Comment: body, Created: start, Updated: start}
	require.NoError(t, original.CreateWithTimestamps(s, actor))
	latest := TaskTraceTeamComment{ID: "daily", Body: body, Author: "user2", Created: start, Updated: start.Add(2 * time.Second)}
	stale := TaskTraceTeamComment{ID: "daily", Body: "<p>intermediate edit</p>", Author: "user2", Created: start, Updated: start.Add(time.Second)}
	for _, event := range []TaskTraceTeamComment{latest, stale, latest} {
		require.NoError(t, taskTraceTeamMergeComments(s, actor, &TaskTraceTeamBinding{}, "root", "user1", root.ID, []TaskTraceTeamComment{event}))
		stored := &TaskComment{}
		_, err := s.ID(original.ID).Get(stored)
		require.NoError(t, err)
		require.Equal(t, body, stored.Comment)
		require.True(t, stored.Updated.Equal(latest.Updated))
	}
}

// The recipient's clock is ahead. A known revision edited or deleted after
// reconnect must beat the old device snapshot even with an earlier wall time.
func TestTaskTraceTeamCommentReconnectClockSkew(t *testing.T) {
	peers := taskTraceLifecyclePeers(t)
	owner, member := peers[0], peers[1]
	future := time.Now().UTC().Truncate(time.Second).Add(2 * time.Hour)
	note := func(id, text string) string {
		return taskTraceTeamAddMarker("<h3>每日进展 · 2026-12-15</h3><p>"+text+"</p>", id, member.actor.Username) //nolint:gosmopolitan
	}
	member.edit(t, func(s *xorm.Session) {
		for _, id := range []string{"edited", "deleted", "same-second"} {
			comment := &TaskComment{TaskID: member.binding.RootTaskID, Comment: note(id, "z-original"), Created: future, Updated: future}
			require.NoError(t, comment.CreateWithTimestamps(s, member.actor))
		}
	})
	member.sync(t)
	owner.sync(t)
	owner.edit(t, func(s *xorm.Session) {
		var comments []*TaskComment
		require.NoError(t, s.Where("task_id = ?", owner.binding.RootTaskID).Find(&comments))
		require.Len(t, comments, 3)
		for _, row := range comments {
			marker, ok := taskTraceTeamReadMarker(row.Comment)
			require.True(t, ok)
			if marker.ID == "deleted" {
				require.NoError(t, row.Delete(s, owner.actor))
				continue
			}
			row.Comment = note(marker.ID, "a-correction")
			require.NoError(t, row.Update(s, owner.actor))
			if marker.ID == "same-second" {
				_, err := s.ID(row.ID).NoAutoTime().Cols("updated").Update(&TaskComment{Updated: future})
				require.NoError(t, err)
			}
		}
	})
	member.edit(t, func(s *xorm.Session) {
		require.NoError(t, (&TaskComment{TaskID: member.binding.RootTaskID, Comment: note("added", "member addition")}).Create(s, member.actor))
	})
	for range 3 {
		owner.sync(t)
		member.sync(t)
	}
	for _, peer := range peers {
		peer.edit(t, func(s *xorm.Session) {
			var comments []*TaskComment
			require.NoError(t, s.Where("task_id = ?", peer.binding.RootTaskID).Find(&comments))
			got := map[string]string{}
			for _, row := range comments {
				marker, ok := taskTraceTeamReadMarker(row.Comment)
				require.True(t, ok)
				got[marker.ID] = row.Comment
			}
			require.Equal(t, map[string]string{
				"edited":      note("edited", "a-correction"),
				"same-second": note("same-second", "a-correction"),
				"added":       note("added", "member addition"),
			}, got, peer.actor.Username)
			require.Len(t, comments, len(got), "merge must not duplicate comments")
		})
	}
}

// A member can still have the old progress when the owner resolves an
// unrelated checklist conflict while both sides are reconnecting.
func TestTaskTraceTeamResolveKeepsProgressDeletion(t *testing.T) {
	peers := taskTraceLifecyclePeers(t)
	owner, member := peers[0], peers[1]
	body := taskTraceTeamAddMarker("<h3>每日进展 · 2026-12-15</h3><p>Withdrawn</p>", "withdrawn", "user1") //nolint:gosmopolitan
	original := &TaskComment{TaskID: owner.binding.RootTaskID, Comment: body}
	owner.edit(t, func(s *xorm.Session) {
		require.NoError(t, original.Create(s, owner.actor))
		owner.list(t, s, "root", func(items map[string]string) { items["shared"] = "Initial" })
	})
	owner.sync(t)
	member.sync(t)

	owner.edit(t, func(s *xorm.Session) {
		require.NoError(t, original.Delete(s, owner.actor))
		owner.list(t, s, "root", func(items map[string]string) {
			items["shared"] = "Owner edit"
			items["owner-only"] = "Owner addition"
		})
	})
	member.edit(t, func(s *xorm.Session) {
		member.list(t, s, "root", func(items map[string]string) {
			items["shared"] = "Member edit"
			items["member-only"] = "Member addition"
		})
	})
	member.sync(t)
	owner.edit(t, func(s *xorm.Session) {
		status, err := TaskTraceTeamSync(s, owner.actor, true)
		require.NoError(t, err)
		require.Len(t, status.Bindings, 1)
		require.Empty(t, status.Bindings[0].LastError)
	})
	owner.edit(t, func(s *xorm.Session) {
		state, err := taskTraceTeamLoadState()
		require.NoError(t, err)
		require.Len(t, state.Bindings[0].Conflicts, 1)
		c := state.Bindings[0].Conflicts[0]
		require.Equal(t, "outstanding:shared", c.Field)
		_, err = TaskTraceTeamResolve(s, owner.actor, TaskTraceTeamResolveRequest{ShareID: owner.binding.ShareID,
			Resolutions: []TaskTraceTeamResolution{{ConflictID: c.ID, Value: c.Options[0].Value}}})
		require.NoError(t, err)
	})
	for range 2 {
		member.sync(t)
		owner.sync(t)
	}
	for _, peer := range peers {
		peer.edit(t, func(s *xorm.Session) {
			list, err := taskTraceReadOutstanding(s, peer.binding.RootTaskID)
			require.NoError(t, err)
			require.Len(t, list.items, 3)
			require.Contains(t, list.original, "Owner addition")
			require.Contains(t, list.original, "Member addition")
			count, err := s.Where("task_id = ? AND comment LIKE ?", peer.binding.RootTaskID, "%Withdrawn%").Count(&TaskComment{})
			require.NoError(t, err)
			require.Zero(t, count, "resolving one item must not revive withdrawn progress")
		})
	}
}

// A permissions dialog can stay open across membership and access changes.
// Reject the whole selection before changing even its first writable field.
func TestTaskTraceTeamResolveChecksCurrentAccess(t *testing.T) {
	member := taskTraceLifecyclePeers(t)[1]
	state, err := taskTraceTeamLoadState()
	require.NoError(t, err)
	binding := &state.Bindings[0]
	binding.Conflicts = []TaskTraceTeamConflict{
		{ID: "title", NodeID: "root", Field: "title", Options: []TaskTraceTeamConflictOption{{Value: "Chosen title"}}},
		{ID: "item", NodeID: "root", Field: "outstanding:one", Options: []TaskTraceTeamConflictOption{{Value: "Chosen item"}}},
	}
	require.NoError(t, taskTraceTeamSaveState(state))
	path := filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "manifest.json")
	var manifest TaskTraceTeamManifest
	require.NoError(t, taskTraceTeamReadManifest(path, &manifest))
	itemKey := taskTraceTeamPermissionKey("root", "one")
	read := []TaskTraceTeamMemberPermission{{Username: member.actor.Username, Read: true}}
	write := []TaskTraceTeamMemberPermission{{Username: member.actor.Username, Read: true, Write: true}}
	title := TaskTraceTeamResolution{ConflictID: "title", Value: "Chosen title"}
	item := TaskTraceTeamResolution{ConflictID: "item", Value: "Chosen item"}
	rejected := func(forbidden bool, choices ...TaskTraceTeamResolution) {
		t.Helper()
		require.NoError(t, taskTraceTeamWriteManifest(path, &manifest))
		s := db.NewSession()
		defer s.Close()
		_, err := TaskTraceTeamResolve(s, member.actor, TaskTraceTeamResolveRequest{ShareID: binding.ShareID, Resolutions: choices})
		require.Error(t, err)
		if forbidden {
			require.ErrorAs(t, err, &ErrGenericForbidden{})
		}
		task, err := GetTaskByIDSimple(s, binding.RootTaskID)
		require.NoError(t, err)
		require.Equal(t, "Root", task.Title)
		list, err := taskTraceReadOutstanding(s, task.ID)
		require.NoError(t, err)
		require.Empty(t, list.items)
		saved, err := taskTraceTeamLoadState()
		require.NoError(t, err)
		require.Equal(t, binding.Conflicts, saved.Bindings[0].Conflicts)
		records, err := taskTraceTeamReadResolutions(binding)
		require.NoError(t, err)
		require.Empty(t, records)
	}

	manifest.Permissions["root"], manifest.Permissions[itemKey] = write, read
	rejected(true, title, item)
	manifest.Permissions["root"], manifest.Permissions[itemKey] = read, write
	rejected(true, title)
	manifest.Members = []string{binding.Owner}
	rejected(false, item)
	manifest.Members = binding.Members
	secret := binding.Secret
	binding.Secret = "revoked"
	require.NoError(t, taskTraceTeamSaveState(state))
	rejected(false, item)
	binding.Secret = secret
	require.NoError(t, taskTraceTeamSaveState(state))
	rejected(false, TaskTraceTeamResolution{ConflictID: "no-longer-pending", Value: "obsolete"})

	// A different device already chose a version while this dialog was open.
	other := map[string]taskTraceTeamResolutionRecord{"root:outstanding:one": {ID: "remote-choice"}}
	_, err = taskTraceTeamPlanResolutions(binding, &manifest, member.actor.Username, other, []TaskTraceTeamResolution{item})
	require.Error(t, err)
	require.Len(t, binding.Conflicts, 2)

	// A member may resolve an independently writable item even if the task
	// itself is read-only. The unselected task conflict remains pending.
	require.NoError(t, taskTraceTeamWriteManifest(path, &manifest))
	member.edit(t, func(s *xorm.Session) {
		_, err := TaskTraceTeamResolve(s, member.actor, TaskTraceTeamResolveRequest{ShareID: binding.ShareID, Resolutions: []TaskTraceTeamResolution{item}})
		require.NoError(t, err)
		list, err := taskTraceReadOutstanding(s, binding.RootTaskID)
		require.NoError(t, err)
		require.Contains(t, list.original, item.Value)
	})
	saved, err := taskTraceTeamLoadState()
	require.NoError(t, err)
	require.Equal(t, binding.Conflicts[:1], saved.Bindings[0].Conflicts)
	records, err := taskTraceTeamReadResolutions(binding)
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, item.Value, records["root:outstanding:one"].Value)
}

func TestTaskTraceTeamCommentRestoreClockSurvivesRepublish(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	version := func(c TaskTraceTeamComment) *TaskTraceTeamSnapshot {
		return &TaskTraceTeamSnapshot{Tasks: []TaskTraceTeamTask{{NodeID: "root", Comments: []TaskTraceTeamComment{c}}}}
	}
	tombstone := TaskTraceTeamComment{ID: "one", Deleted: true, Updated: now.Add(time.Hour)}
	restored := TaskTraceTeamComment{ID: "one", Body: "<p>restored</p>", Updated: now}
	published := version(restored)
	taskTraceTeamReconcileLocalCommentEvents(published, version(tombstone), now)
	clock := published.Tasks[0].Comments[0].Updated
	require.True(t, clock.After(tombstone.Updated))
	again := version(restored)
	taskTraceTeamReconcileLocalCommentEvents(again, published, now.Add(time.Minute))
	require.Equal(t, clock, again.Tasks[0].Comments[0].Updated, "republishing unchanged content must preserve its event clock")
}

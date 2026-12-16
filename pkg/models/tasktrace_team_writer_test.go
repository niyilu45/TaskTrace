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

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestTaskTraceLegacyPublicationRequiresVerifiedGeneration(t *testing.T) {
	binding := TaskTraceTeamBinding{ShareID: "share", RootTaskID: 123, LastSnapshotHash: "first"}
	generation, err := taskTraceTeamCheckpointGeneration(&binding)
	require.NoError(t, err)
	j := taskTraceTeamSyncJournal{Generation: generation}
	binding.LastSnapshotHash = "uncommitted"
	j.verifyLegacyPublication(&binding)
	require.Empty(t, j.PublishedHash)
	binding.LastSnapshotHash = "first"
	binding.RootTaskID++
	j.verifyLegacyPublication(&binding)
	require.Empty(t, j.PublishedHash)
	binding.RootTaskID--
	j.verifyLegacyPublication(&binding)
	require.Equal(t, "first", j.PublishedHash)
	j.PublishedHash = "recorded"
	j.verifyLegacyPublication(&binding)
	require.Equal(t, "recorded", j.PublishedHash)
}

func TestTaskTraceWriterRequiresCommittedMatchingPublication(t *testing.T) {
	binding := TaskTraceTeamBinding{
		Repository: t.TempDir(), ShareID: "share", Secret: "secret", Owner: "Alice",
		RootTaskID: 12, NodeTasks: map[string]int64{"root": 12},
	}
	manifest := TaskTraceTeamManifest{ShareID: "share", RootNode: "root"}
	published := TaskTraceTeamSnapshot{
		Schema: taskTraceTeamSchema, Actor: "Bob", DeviceID: "device", ShareID: "share",
		Tasks: []TaskTraceTeamTask{{NodeID: "root", Title: "original"}},
	}
	binding.LastSnapshotHash = taskTraceTeamSnapshotHash(published)
	journal := taskTraceTeamSyncJournal{Before: binding, PublishedHash: binding.LastSnapshotHash}
	changed := func(s TaskTraceTeamSnapshot, j *taskTraceTeamSyncJournal) bool {
		return taskTraceWriterDiverged(&binding, &manifest, "Bob", "device", j, &s)
	}

	published.Updated = time.Now()
	published.Avatar = "new profile"
	published.Base = map[string]TaskTraceTeamBase{"root": {Title: "previous base"}}
	require.False(t, changed(published, &journal))
	published.Tasks[0].Comments = []TaskTraceTeamComment{{ID: "new", Body: "uploaded on another PC"}}
	require.True(t, changed(published, &journal))
	require.False(t, changed(published, nil), "an uncommitted transaction is not a separate device")
	for _, modify := range []func(*taskTraceTeamSyncJournal){
		func(j *taskTraceTeamSyncJournal) { j.PublishedHash = "" },
		func(j *taskTraceTeamSyncJournal) { j.PublishedHash = "different" },
		func(j *taskTraceTeamSyncJournal) { j.Before.Repository = "old-destination" },
		func(j *taskTraceTeamSyncJournal) { j.Before.Secret = "different" },
		func(j *taskTraceTeamSyncJournal) { j.Before.RootTaskID++ },
		func(j *taskTraceTeamSyncJournal) { j.Before.WriterDeviceID = uuid.NewString() },
	} {
		copyJournal := journal
		modify(&copyJournal)
		require.False(t, changed(published, &copyJournal))
	}
	for _, modify := range []func(*TaskTraceTeamSnapshot){
		func(s *TaskTraceTeamSnapshot) { s.DeviceID = "other" },
		func(s *TaskTraceTeamSnapshot) { s.Actor = "other" },
		func(s *TaskTraceTeamSnapshot) { s.ShareID = "other" },
		func(s *TaskTraceTeamSnapshot) { s.Tasks = []TaskTraceTeamTask{{NodeID: "unrelated"}} },
	} {
		copySnapshot := published
		modify(&copySnapshot)
		require.False(t, changed(copySnapshot, &journal))
	}
}

func TestTaskTraceWriterForkDoesNotDeleteUnseenProgress(t *testing.T) {
	binding := TaskTraceTeamBinding{
		Repository: t.TempDir(), ShareID: "share", Secret: "secret", Owner: "Alice",
		RootTaskID: 12, NodeTasks: map[string]int64{"root": 12},
		Base: map[string]TaskTraceTeamBase{"root": {Title: "original"}},
	}
	manifest := TaskTraceTeamManifest{ShareID: "share", RootNode: "root", Owner: "Alice", Members: []string{"Alice", "Bob"}}
	snapshot := TaskTraceTeamSnapshot{
		Schema: taskTraceTeamSchema, Actor: "Bob", DeviceID: "device", ShareID: "share",
		Tasks: []TaskTraceTeamTask{{NodeID: "root", Comments: []TaskTraceTeamComment{{ID: "seen", Body: "First report"}}}},
	}
	binding.LastSnapshotHash = taskTraceTeamSnapshotHash(snapshot)
	journal := taskTraceTeamSyncJournal{Before: binding, Previous: &snapshot, PublishedHash: binding.LastSnapshotHash}
	remote := snapshot
	remote.Tasks = []TaskTraceTeamTask{{NodeID: "root", Comments: []TaskTraceTeamComment{
		{ID: "seen", Body: "First report"}, {ID: "unseen", Body: "Report on PC1"},
	}}}
	require.NoError(t, taskTraceTeamWriteSnapshot(&binding, remote))
	previous, err := taskTraceTeamWriterBaseline(&binding, &manifest, "Bob", "device", &journal, nil)
	require.NoError(t, err)
	require.NotNil(t, previous)
	require.NotEmpty(t, binding.WriterDeviceID)
	require.Equal(t, binding.WriterDeviceID, previous.DeviceID)
	require.NotEqual(t, remote.DeviceID, binding.WriterDeviceID)
	local := TaskTraceTeamSnapshot{
		Schema: taskTraceTeamSchema, Actor: "Bob", DeviceID: binding.writerDevice("device"), ShareID: "share",
		Tasks: []TaskTraceTeamTask{{NodeID: "root", Comments: []TaskTraceTeamComment{{ID: "second", Body: "Report on PC2"}}}},
	}
	taskTraceTeamReconcileLocalCommentEvents(&local, previous, time.Now())
	require.Len(t, local.Tasks[0].Comments, 2)
	require.Equal(t, "seen", local.Tasks[0].Comments[1].ID)
	require.True(t, local.Tasks[0].Comments[1].Deleted)
	require.NoError(t, taskTraceTeamWriteSnapshot(&binding, local))
	original, err := taskTraceTeamReadPublishedView(&binding, "Bob", "device")
	require.NoError(t, err)
	require.Equal(t, remote.Tasks, original.Tasks)
	binding.LastSnapshotHash = taskTraceTeamSnapshotHash(local)
	stable := taskTraceTeamSyncJournal{Before: binding, PublishedHash: binding.LastSnapshotHash}
	latest, err := taskTraceTeamWriterBaseline(&binding, &manifest, "Bob", "device", &stable, nil)
	require.NoError(t, err)
	require.Equal(t, local.DeviceID, latest.DeviceID)
	require.Equal(t, local.DeviceID, binding.WriterDeviceID)
}

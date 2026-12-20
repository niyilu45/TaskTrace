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

func TestTaskTraceTeamNoticeCorrectionAcrossLinks(t *testing.T) {
	task := Task{ID: 1, UID: uuid.NewString()}
	old := TaskTraceTeamComment{ID: uuid.NewString(), Body: "Original", Updated: time.Unix(100, 0)}
	edit := TaskTraceTeamComment{ID: old.ID, Body: "Correction", Updated: old.Updated}
	now := time.Unix(101, 213774500)
	edit.trackDiscussionChange(old, nil, nil, "device", now)
	child := taskTraceTeamProgressChange{NodeID: "child", Comment: edit}
	edit.Updated = edit.Updated.Truncate(time.Second)
	edit.trackDiscussionChange(old, nil, nil, "device", now.Add(time.Second))
	parent := taskTraceTeamProgressChange{NodeID: "parent", Comment: edit}
	event := taskTraceTeamNoticeEventID("device", "Alice", &task, &child)
	require.NotEmpty(t, event)
	require.Equal(t, event, taskTraceTeamNoticeEventID("device", "Alice", &task, &parent))
	parent.Comment.Body = "Another correction"
	require.NotEqual(t, event, taskTraceTeamNoticeEventID("device", "Alice", &task, &parent))
	parent.Comment.Body = child.Comment.Body
	parent.Comment.Updated = parent.Comment.Updated.Add(time.Second)
	require.NotEqual(t, event, taskTraceTeamNoticeEventID("device", "Alice", &task, &parent))
}

func TestTaskTraceTeamNoticeEventIdentity(t *testing.T) {
	task := Task{ID: 1, UID: uuid.NewString()}
	original := taskTraceTeamProgressChange{
		NodeID: "root", TaskTitle: "Task",
		Comment: TaskTraceTeamComment{ID: uuid.NewString(), Body: "Report", Created: time.Unix(500, 0)},
	}
	event := taskTraceTeamNoticeEventID("device", "Alice", &task, &original)
	require.True(t, taskTraceTeamEventNotice(event))
	parent := original
	parent.NodeID, parent.TaskTitle = "nested", "Renamed"
	parent.Comment.Body = taskTraceTeamAddMarker(original.Comment.Body, original.Comment.ID, "Alice")
	require.Equal(t, event, taskTraceTeamNoticeEventID("device", "alice", &task, &parent))

	// Text, actor, and second-level timestamps can all coincide by chance.
	require.NotEqual(t, event, taskTraceTeamNoticeEventID("other", "Alice", &task, &original))
	require.NotEqual(t, event, taskTraceTeamNoticeEventID("device", "Bob", &task, &original))
	require.NotEqual(t, event, taskTraceTeamNoticeEventID("device", "Alice", &Task{ID: 2, UID: task.UID}, &original))
	require.NotEqual(t, event, taskTraceTeamNoticeEventID("device", "Alice", &Task{ID: 1, UID: uuid.NewString()}, &original))
	revision := original
	revision.Comment.ID = uuid.NewString()
	require.NotEqual(t, event, taskTraceTeamNoticeEventID("device", "Alice", &task, &revision))
	revision = original
	revision.Comment.Updated = original.Comment.Created.Add(time.Second)
	require.NotEqual(t, event, taskTraceTeamNoticeEventID("device", "Alice", &task, &revision))
	revision = original
	revision.Comment.Body += " correction"
	require.NotEqual(t, event, taskTraceTeamNoticeEventID("device", "Alice", &task, &revision))

	require.Empty(t, taskTraceTeamNoticeEventID("device", "Alice", &Task{ID: 1}, &original))
	require.Empty(t, taskTraceTeamNoticeEventID("", "Alice", &task, &original))
	legacy := taskTraceTeamProgressNotificationID("child", "Alice", &original)
	require.False(t, taskTraceTeamEventNotice(legacy))
	require.NotEqual(t, taskTraceTeamNotificationHistoryKey("child", legacy), taskTraceTeamNotificationHistoryKey("parent", legacy))

	notices := taskTraceTeamDistinctNotices([]TaskTraceTeamNotification{
		{ShareID: "child", ID: event, TaskID: 1, SharedCommentID: original.Comment.ID, Read: true},
		{ShareID: "parent", ID: event, TaskID: 2, SharedCommentID: original.Comment.ID, CommentID: 3},
		{ShareID: "child", ID: legacy}, {ShareID: "parent", ID: legacy},
	})
	require.Len(t, notices, 3)
	require.Equal(t, "parent", notices[0].ShareID)
	require.True(t, notices[0].Read)
}

func TestTaskTraceTeamNoticeEventReceipts(t *testing.T) {
	t.Setenv("TASKTRACE_DATA_ROOT", t.TempDir())
	event := taskTraceTeamNoticeEventID("device", "Alice", &Task{ID: 1, UID: uuid.NewString()}, &taskTraceTeamProgressChange{
		Comment: TaskTraceTeamComment{ID: uuid.NewString(), Created: time.Unix(500, 0)},
	})
	ids := map[string]bool{event: true}
	require.NoError(t, taskTraceTeamMarkEventsRead("Bob", ids))
	state, err := taskTraceNotificationHistoryLoad("Bob")
	require.NoError(t, err)
	require.True(t, state.ReadEvents[event])
	other, err := taskTraceNotificationHistoryLoad("Carol")
	require.NoError(t, err)
	require.Empty(t, other.ReadEvents)

	var records []taskTraceNotificationHistoryRecord
	for _, link := range []string{"child", "parent"} {
		records = append(records, taskTraceNotificationHistoryRecord{TaskTraceNotificationHistoryEntry: TaskTraceNotificationHistoryEntry{
			ID:   taskTraceTeamNotificationHistoryKey(link, event),
			Team: &TaskTraceTeamNotification{ID: event, ShareID: link, NodeID: link + "-node"},
		}})
	}
	require.NoError(t, taskTraceArchiveNotifications("Bob", taskTraceTeamGroupArchived(records)))
	require.NoError(t, taskTraceTeamMarkEventsRead("Bob", ids), "replaying a file after clearing must not recreate its read receipt")
	state, err = taskTraceNotificationHistoryLoad("Bob")
	require.NoError(t, err)
	require.Empty(t, state.ReadEvents)
	require.Len(t, state.Entries, 1)
	require.True(t, state.Dismissed[taskTraceTeamNotificationHistoryKey("parent", event)])
	require.True(t, state.Dismissed[taskTraceTeamNotificationHistoryKey("child", event)])
	team := taskTraceTeamState{Bindings: []TaskTraceTeamBinding{
		{Repository: t.TempDir(), Owner: "Bob", ShareID: "child", NodeTasks: map[string]int64{"child-node": 1}, DeniedRead: map[string]bool{"child-node": true}},
		{Repository: t.TempDir(), Owner: "Bob", ShareID: "parent", NodeTasks: map[string]int64{"parent-node": 2}},
	}}
	view := newTaskTraceTeamHistoryView("Bob")
	target := view.resolve(nil, &team, &state.Entries[0])
	require.NotNil(t, target)
	require.Equal(t, "parent", target.ShareID)
	require.EqualValues(t, 2, target.TaskID)
	team.Bindings[1].DeniedRead = map[string]bool{"parent-node": true}
	require.Nil(t, view.resolve(nil, &team, &state.Entries[0]))
}

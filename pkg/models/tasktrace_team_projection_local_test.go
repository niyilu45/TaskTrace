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

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/user"

	"github.com/stretchr/testify/require"
)

func TestTaskTraceTeamApplyPreservesLocalSettings(t *testing.T) {
	db.LoadAndAssertFixtures(t)
	s := db.NewSession()
	defer s.Close()

	actor := &user.User{
		ID:       1,
		Username: "user1",
	}
	due := time.Date(2030, time.January, 10, 9, 0, 0, 0, time.UTC)
	task := &Task{
		Title:      "Local task",
		ProjectID:  1,
		Priority:   4,
		HexColor:   "aa1122",
		RepeatMode: TaskRepeatModeMonth,
		StartDate:  due.Add(-time.Hour),
		DueDate:    due,
		EndDate:    due.Add(time.Hour),
		IsFavorite: true,
		Assignees:  []*user.User{actor},
		Reminders: []*TaskReminder{
			{
				Reminder:   due.Add(-24 * time.Hour),
				RepeatRule: `{"weekdays":[1,4],"startDate":"2030-01-01","endDate":"2030-01-31","time":"09:00","times":{"4":"16:00"}}`,
			},
			{
				RelativeTo:     ReminderRelationDueDate,
				RelativePeriod: -60,
			},
		},
	}
	require.NoError(t, task.Create(s, actor))
	reminders, err := getRemindersForTasks(s, []int64{task.ID})
	require.NoError(t, err)
	require.Len(t, reminders, 2)
	const description = `<ul><li data-checked="true">Keep this checked</li></ul>`
	check := func(title string, status TaskStatus, bucketID int64, progress float64) {
		t.Helper()
		saved := &Task{ID: task.ID}
		require.NoError(t, saved.ReadOne(s, actor))
		require.Equal(t, title, saved.Title)
		require.Equal(t, description, saved.Description)
		require.Equal(t, status, saved.Status)
		require.Equal(t, status == TaskStatusDone, saved.Done)
		require.Equal(t, !saved.Done, saved.DoneAt.IsZero())
		require.InDelta(t, progress, saved.PercentDone, .00001)
		require.Equal(t, task.Priority, saved.Priority)
		require.Equal(t, task.HexColor, saved.HexColor)
		require.True(t, saved.IsFavorite)
		require.Len(t, saved.Assignees, 1)
		require.Equal(t, actor.ID, saved.Assignees[0].ID)
		require.Equal(t, task.RepeatMode, saved.RepeatMode)
		require.True(t, saved.DueDate.Equal(due))
		require.True(t, saved.StartDate.Equal(task.StartDate))
		require.True(t, saved.EndDate.Equal(task.EndDate))
		require.Equal(t, reminders, saved.Reminders)
		var bucket TaskBucket
		found, err := s.Where("project_view_id = ? AND task_id = ?", 4, task.ID).Get(&bucket)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, bucketID, bucket.BucketID)
	}
	require.NoError(t, taskTraceTeamApplyTaskFields(s, actor, task.ID, "Renamed", description, false, TaskStatusDoing, .4))
	check("Renamed", TaskStatusDoing, 1, .4)
	require.NoError(t, taskTraceTeamApplyTaskFields(s, actor, task.ID, "Completed", description, true, TaskStatusDone))
	check("Completed", TaskStatusDone, 3, .4)
	require.NoError(t, taskTraceTeamApplyTaskFields(s, actor, task.ID, "Reopened", description, false, TaskStatusHold, 0))
	check("Reopened", TaskStatusHold, 1, 0)
	require.Error(t, taskTraceTeamApplyTaskFields(s, actor, task.ID, "Invalid", "", false, "invalid"))
	check("Reopened", TaskStatusHold, 1, 0)
}

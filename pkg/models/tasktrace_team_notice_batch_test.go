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

	"github.com/stretchr/testify/require"
)

func TestTaskTraceTeamProgressChangesBatch(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	row := func(id, author, body string) TaskTraceTeamComment {
		return TaskTraceTeamComment{
			ID:      id,
			Author:  author,
			Body:    taskTraceTeamAddMarker(body, id, author),
			Created: now,
			Updated: now,
		}
	}
	old := TaskTraceTeamSnapshot{
		DeviceID: "local",
		Tasks: []TaskTraceTeamTask{{
			NodeID: "root",
			Comments: []TaskTraceTeamComment{
				row("same", "alice", "unchanged"),
				row("edited", "bob", "old"),
				row("photo", "alice", `<img src="/api/v1/tasks/1/attachments/10">`),
			},
			Attachments: []TaskTraceTeamAttachment{{
				ID:                 "image-digest",
				SourceTaskID:       1,
				SourceAttachmentID: 10,
			}},
		}},
	}
	edit := row("edited", "bob", "corrected")
	edit.Edits = taskTraceDiscussionEdits{"local": 1}
	removed := row("removed", "alice", "")
	removed.Deleted = true
	current := TaskTraceTeamSnapshot{
		DeviceID: "local",
		Tasks: []TaskTraceTeamTask{
			{
				NodeID: "root",
				Comments: []TaskTraceTeamComment{
					row("same", "alice", "unchanged"),
					row("new", "alice", "content"),
					row("passive", "bob", "imported"),
					edit,
					removed,
					row("photo", "alice", `<img src="/api/v1/tasks/2/attachments/3">`),
				},
				Attachments: []TaskTraceTeamAttachment{{
					ID:                 "image-digest",
					SourceTaskID:       2,
					SourceAttachmentID: 3,
				}},
			},
			{
				NodeID: "child",
				Comments: []TaskTraceTeamComment{
					row("child-report", "alice", "content"),
				},
			},
		},
	}
	require.Empty(t, taskTraceTeamProgressChanges(nil, current, "alice"))
	require.Empty(t, taskTraceTeamProgressChanges(&current, current, "alice"))
	changes := taskTraceTeamProgressChanges(&old, current, "alice")
	require.Len(t, changes, 3)
	require.Equal(t, "new", changes[0].Comment.ID)
	require.Equal(t, "edited", changes[1].Comment.ID)
	require.Equal(t, "child", changes[2].NodeID)
	require.Equal(t, "child-report", changes[2].Comment.ID)
}

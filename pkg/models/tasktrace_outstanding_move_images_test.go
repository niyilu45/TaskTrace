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
	"bytes"
	"fmt"
	"strings"
	"testing"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/files"
	"code.vikunja.io/api/pkg/user"

	"github.com/stretchr/testify/require"
)

func TestTaskTraceOutstandingMoveImages(t *testing.T) {
	add := func(t *testing.T, taskID int64, body string) *TaskAttachment {
		t.Helper()
		s := db.NewSession()
		defer s.Close()
		attachment := &TaskAttachment{TaskID: taskID}
		require.NoError(t, attachment.NewAttachment(s, bytes.NewReader([]byte(body)), "photo.png", uint64(len(body)), &user.User{ID: 1}))
		require.NoError(t, s.Commit())
		return attachment
	}
	path := func(image *TaskAttachment) string {
		return fmt.Sprintf("/api/v1/tasks/%d/attachments/%d", image.TaskID, image.ID)
	}
	move := func(from, to int64) *TaskTraceOutstandingMove {
		return &TaskTraceOutstandingMove{
			TaskID:       from,
			TargetTaskID: to,
			ItemID:       "move",
		}
	}

	t.Run("editor aliases, different uploads and repeated moves reuse visible content", func(t *testing.T) {
		db.LoadAndAssertFixtures(t)
		files.InitTestFileFixtures(t)
		original := add(t, 1, "one image")
		second := add(t, 1, "one image")
		other := add(t, 2, "two image")
		note := fmt.Sprintf(`<img data-src="%s?preview=small" src="#" alt="first"><aside data-tasktrace-outstanding-note="true" hidden><p>note</p><img data-tasktrace-src="%s" src="blob:temporary"><img src="%s"></aside>`,
			strings.Replace(path(original), "/v1/", "/v2/", 1), path(second), path(original))
		taskTraceSeedList(t, 1, taskTraceOutstandingItem{id: "move", content: note})
		first := move(1, 2)
		require.NoError(t, taskTraceMove(t, first))
		require.Len(t, first.createdFiles, 1)
		s := db.NewSession()
		defer s.Close()
		var copied TaskAttachment
		exists, err := s.Where("file_id = ?", first.createdFiles[0]).Get(&copied)
		require.NoError(t, err)
		require.True(t, exists)
		require.NoError(t, s.Commit())
		body := taskTraceReadList(t, 2).items[0].content
		require.Equal(t, 3, strings.Count(body, `src="`+path(&copied)+`"`))
		require.Contains(t, body, `alt="first"`)
		require.Contains(t, body, "<p>note</p>")
		require.NotContains(t, body, "blob:")
		require.NotContains(t, body, "/tasks/1/")
		require.NotContains(t, body, path(other)+`"`)
		for range 2 {
			back := move(2, 1)
			require.NoError(t, taskTraceMove(t, back))
			require.Empty(t, back.createdFiles)
			require.Equal(t, 3, strings.Count(taskTraceReadList(t, 1).items[0].content, `src="`+path(original)+`"`))
			again := move(1, 2)
			require.NoError(t, taskTraceMove(t, again))
			require.Empty(t, again.createdFiles)
			require.Equal(t, body, taskTraceReadList(t, 2).items[0].content)
		}
	})

	t.Run("restricted and missing target images never satisfy a copy", func(t *testing.T) {
		db.LoadAndAssertFixtures(t)
		files.InitTestFileFixtures(t)
		source := add(t, 1, "secret")
		restricted := add(t, 2, "secret")
		missing := add(t, 2, "secret")
		s := db.NewSession()
		defer s.Close()
		_, err := s.ID(restricted.ID).Cols("task_trace_restricted").Update(&TaskAttachment{TaskTraceRestricted: true})
		require.NoError(t, err)
		require.NoError(t, s.Commit())
		require.NoError(t, files.DeleteBlob(missing.FileID))
		taskTraceSeedList(t, 1, taskTraceOutstandingItem{id: "move", content: `<img src="` + path(source) + `">`})
		toTarget := move(1, 2)
		require.NoError(t, taskTraceMove(t, toTarget))
		require.Len(t, toTarget.createdFiles, 1)
		body := taskTraceReadList(t, 2).items[0].content
		require.Contains(t, body, "/tasks/2/attachments/")
		require.NotContains(t, body, path(restricted)+`"`)
		require.NotContains(t, body, path(missing)+`"`)
	})

	t.Run("restricted retained reference aborts before reusing matching bytes", func(t *testing.T) {
		db.LoadAndAssertFixtures(t)
		files.InitTestFileFixtures(t)
		source := add(t, 1, "secret")
		add(t, 2, "secret")
		s := db.NewSession()
		defer s.Close()
		_, err := s.ID(source.ID).Cols("task_trace_restricted").Update(&TaskAttachment{TaskTraceRestricted: true})
		require.NoError(t, err)
		require.NoError(t, s.Commit())
		taskTraceSeedList(t, 1, taskTraceOutstandingItem{id: "move", content: `<img src="#" data-tasktrace-src="` + path(source) + `">`})
		require.ErrorAs(t, taskTraceMove(t, move(1, 2)), new(ErrTaskAttachmentDoesNotExist))
		require.Len(t, taskTraceReadList(t, 1).items, 1)
		require.Empty(t, taskTraceReadList(t, 2).items)
	})
}

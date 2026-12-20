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
	"image"
	"image/color"
	"image/png"
	"io"
	"testing"
	"testing/iotest"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/files"
	"code.vikunja.io/api/pkg/user"

	"github.com/stretchr/testify/require"
	"xorm.io/xorm/schemas"
)

func TestTaskTraceAttachmentReplay(t *testing.T) {
	if db.Type() != schemas.SQLITE {
		t.Skip("local image upload retries rely on the SQLite writer reservation")
	}
	db.LoadAndAssertFixtures(t)
	files.InitTestFileFixtures(t)
	t.Setenv("TASKTRACE_TEAM_ROOT", t.TempDir())
	t.Setenv("TASKTRACE_DATA_ROOT", t.TempDir())
	s := db.NewSession()
	defer s.Close()

	const name = "tasktrace-progress-8bd2d1f7-43e9-4be9-a703-503626169bc7.png"
	const taskID int64 = 19
	writer := &user.User{ID: 1}
	owner := &user.User{ID: 6}
	picture := func(red byte) []byte {
		t.Helper()
		bitmap := image.NewRGBA(image.Rect(0, 0, 1, 1))
		bitmap.Set(0, 0, color.RGBA{
			R: red,
			A: 255,
		})
		var output bytes.Buffer
		encoder := png.Encoder{CompressionLevel: png.NoCompression}
		require.NoError(t, encoder.Encode(&output, bitmap))
		return output.Bytes()
	}
	part := func(filename string, data []byte) *AttachmentToUpload {
		return &AttachmentToUpload{
			Filename: filename,
			Reader:   bytes.NewReader(data),
			Size:     uint64(len(data)),
		}
	}
	send := func(actor *user.User, task int64, filename string, data []byte) *TaskAttachment {
		t.Helper()
		rows, failures, err := UploadTaskAttachments(s, actor, task, []*AttachmentToUpload{part(filename, data)})
		require.NoError(t, err)
		require.Empty(t, failures)
		require.Len(t, rows, 1)
		require.Positive(t, rows[0].ID)
		require.Equal(t, filename, rows[0].File.Name)
		require.Equal(t, actor.ID, rows[0].CreatedBy.ID)
		return rows[0]
	}

	original, other := picture(1), picture(2)
	require.Len(t, other, len(original))
	first := send(writer, taskID, name, original)
	require.Equal(t, first.ID, send(writer, taskID, name, original).ID)
	require.NotEqual(t, first.ID, send(owner, taskID, name, original).ID)
	require.NotEqual(t, first.ID, send(writer, 1, name, original).ID)
	changed := send(writer, taskID, name, other)
	require.NotEqual(t, first.ID, changed.ID)
	require.Equal(t, changed.ID, send(writer, taskID, name, other).ID)
	require.Equal(t, first.ID, send(writer, taskID, name, original).ID)

	// A failed part cannot acknowledge an unreadable upload, nor prevent a
	// second part in this transaction from recovering its original receipt.
	broken := part(name, original)
	broken.Reader = struct {
		io.Reader
		io.Seeker
	}{
		Reader: iotest.ErrReader(io.ErrUnexpectedEOF),
		Seeker: bytes.NewReader(original),
	}
	rows, failures, err := UploadTaskAttachments(s, writer, taskID, []*AttachmentToUpload{
		broken,
		part(name, original),
	})
	require.NoError(t, err)
	require.Len(t, failures, 1)
	require.ErrorIs(t, failures[0], io.ErrUnexpectedEOF)
	require.Len(t, rows, 1)
	require.Equal(t, first.ID, rows[0].ID)

	first.TaskTraceRestricted = true
	_, err = s.ID(first.ID).Cols("task_trace_restricted").Update(first)
	require.NoError(t, err)
	visible := send(writer, taskID, name, original)
	require.NotEqual(t, first.ID, visible.ID)
	require.NoError(t, files.DeleteBlob(visible.FileID))
	restored := send(writer, taskID, name, original)
	require.NotEqual(t, visible.ID, restored.ID)
	require.NoError(t, restored.File.Save(bytes.NewReader(other)))
	valid := send(writer, taskID, name, original)
	require.NotEqual(t, restored.ID, valid.ID)
	require.Equal(t, valid.ID, send(writer, taskID, name, original).ID)

	for _, ordinary := range []string{"screenshot.png", "tasktrace-progress-screenshot.png", "tasktrace-progress-1234.png"} {
		previous := send(writer, taskID, ordinary, original)
		require.NotEqual(t, previous.ID, send(writer, taskID, ordinary, original).ID)
	}
	text := []byte("ordinary document")
	document := send(writer, taskID, name, text)
	require.NotEqual(t, document.ID, send(writer, taskID, name, text).ID)

	// A match can follow a full page of same-name, same-length images.
	const compact = "tasktrace-progress-5b24185f3b364436aeb3ba8e12153178.png"
	for red := byte(10); red < 28; red++ {
		row := &TaskAttachment{TaskID: taskID}
		require.NoError(t, row.NewAttachment(s, bytes.NewReader(picture(red)), compact, uint64(len(original)), writer))
	}
	last := send(writer, taskID, compact, original)
	require.Equal(t, last.ID, send(writer, taskID, compact, original).ID)

	t.Setenv("TASKTRACE_DATA_ROOT", "")
	require.NotEqual(t, valid.ID, send(writer, taskID, name, original).ID)
	require.NoError(t, s.Rollback())
}

func TestTaskTraceAttachmentReplayAfterRevocation(t *testing.T) {
	actor, binding, _, _ := taskTraceSharedParentForSubtask(t, false)
	s := db.NewSession()
	defer s.Close()
	row := &TaskAttachment{TaskID: binding.RootTaskID}
	const filename = "tasktrace-progress-03cde59e-cf5c-45c4-8423-72f091b69f61.png"
	var data bytes.Buffer
	require.NoError(t, png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	require.NoError(t, row.NewAttachment(s, bytes.NewReader(data.Bytes()), filename, uint64(data.Len()), actor))
	rows, _, err := UploadTaskAttachments(s, actor, row.TaskID, []*AttachmentToUpload{{
		Filename: filename,
		Reader:   bytes.NewReader(data.Bytes()),
		Size:     uint64(data.Len()),
	}})
	require.True(t, IsErrGenericForbidden(err))
	require.Empty(t, rows)
	require.NoError(t, s.Rollback())
}

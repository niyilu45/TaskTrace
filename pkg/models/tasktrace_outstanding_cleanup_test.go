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
	"io"
	"testing"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/files"
	"code.vikunja.io/api/pkg/user"

	"github.com/stretchr/testify/require"
	"xorm.io/xorm/schemas"
)

func TestTaskTraceOutstandingMoveCleanupPreservesReusedFile(t *testing.T) {
	if db.Type() != schemas.SQLITE {
		t.Skip("rolled-back autoincrement IDs are reused by SQLite")
	}
	db.LoadAndAssertFixtures(t)
	files.InitTestFileFixtures(t)
	taskTraceSeedList(t, 1, taskTraceOutstandingItem{
		id:      "move",
		content: `<img src="/api/v1/tasks/1/attachments/1"><img src="/api/v1/tasks/1/attachments/999999">`,
	})
	move := &TaskTraceOutstandingMove{TaskID: 1, TargetTaskID: 2, ItemID: "move"}
	require.Error(t, taskTraceRunMove(move))
	require.Len(t, move.createdFiles, 1)

	// Schedule another upload in the gap between rollback and cleanup.
	body := []byte("a new upload committed by another request")
	upload, err := files.Create(bytes.NewReader(body), "other.png", uint64(len(body)), &user.User{ID: 1})
	require.NoError(t, err)
	require.Equal(t, move.createdFiles[0], upload.ID)

	move.CleanupCreatedFiles()
	require.Empty(t, move.createdFiles)
	require.NoError(t, upload.LoadFileByID())
	defer upload.File.Close()
	actual, err := io.ReadAll(upload.File)
	require.NoError(t, err)
	require.Equal(t, body, actual)
}

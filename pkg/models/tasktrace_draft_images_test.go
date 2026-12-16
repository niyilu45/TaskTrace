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
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"code.vikunja.io/api/pkg/config"
	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/files"

	"github.com/stretchr/testify/require"
)

func TestTaskTraceDraftImageLinks(t *testing.T) {
	require.Equal(t, map[int64]int64{11: 3, 12: 3, 13: 4, 14: 0}, taskTraceDraftImageLinks(`{
		"progress":"<img src=\"blob:temp\" data-src=\"/api/v1/tasks/3/attachments/11\"><a href=\"/api/v2/tasks/3/attachments/12\">file</a>",
		"note":"<img src=\"http://127.0.0.1:3456/api/v1/tasks/4/attachments/13?preview=large\">",
		"images":[{"attachmentId":14},{"source":"\\/api\\/v1\\/tasks\\/3\\/attachments\\/11"}]
	}`))
	require.Equal(t, map[int64]int64{42: 3}, taskTraceDraftImageLinks(`{"images":[{"source":"\/api\/v2\/tasks\/3\/attachments\/42"}]}`))
	for _, draft := range []string{
		`{"text":"unfinished","images":[{"data":"data:image/png;base64,AAAA"}]}`,
		`{"progress":"<p>/api/v1/tasks/1/attachments/23</p><img src='blob:offline'>"}`,
		`{"progress":"<img src='https://others.example/api/v1/tasks/1/attachments/4'>"}`,
		`{"source":"<img src='/api/v1/tasks/1/attachments/2'>","base":{"imageKeys":["/api/v1/tasks/1/attachments/4"]}}`,
	} {
		require.Empty(t, taskTraceDraftImageLinks(draft))
	}
}

func TestTaskTraceDraftAttachmentLifecycle(t *testing.T) {
	s, link, file, now := taskTraceImageCleanupTest(t)
	require.NoError(t, s.Commit())
	require.NoError(t, s.Close())

	// The cleaner has finished its initial read, then a new draft wins the writer.
	cleaner := taskTraceImageCleaner{writeBudget: 10 * time.Second, draftVersion: taskTraceDraftImageVersion.Load()}
	previous, err := taskTraceCleanupDraftReferences()
	require.NoError(t, err)
	path := filepath.Join(config.ServiceRootpath.GetString(), ".cache", "tasktrace-drafts", "1", "outstanding", "1", "new.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	save := func(draft string) error {
		return TaskTracePublishDraft(draft, func() error {
			return os.WriteFile(path, []byte(draft), 0o600)
		})
	}
	cached := fmt.Sprintf(`{"images":[{"attachmentId":%d}]}`, link.ID)
	require.NoError(t, save(cached))
	require.ErrorIs(t, cleaner.cleanImage(file.ID, now, previous, files.DeleteBlob), errTaskTraceDraftScanChanged)
	require.NoError(t, taskTraceRunImageCleanupTest(now, files.DeleteBlob))

	detach := func() error {
		tx := db.NewSession()
		defer tx.Close()
		if err := db.ReserveWrite(tx); err != nil {
			return err
		}
		if err := (taskTraceUndoMoveFiles{file.ID: link.TaskID}).detach(tx, link.CreatedByID); err != nil {
			return err
		}
		return tx.Commit()
	}
	require.ErrorAs(t, detach(), new(ErrTaskTraceUndoConflict))
	// The user removes the image. Now undo wins; a delayed cache write must
	// not replace the valid text draft with an already detached image.
	const plain = `{"text":"keep this offline edit"}`
	require.NoError(t, save(plain))
	require.NoError(t, detach())
	require.ErrorIs(t, save(cached), ErrTaskTraceDraftAttachmentMissing)
	require.ErrorIs(t, save(fmt.Sprintf(`{"note":"<img src='/api/v1/tasks/1/attachments/%d'>"}`, link.ID)), ErrTaskTraceDraftAttachmentMissing)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.JSONEq(t, plain, string(raw))
}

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
	"io"
	"strings"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/files"
	"code.vikunja.io/api/pkg/web"

	"xorm.io/xorm"
	"xorm.io/xorm/schemas"
)

// The desktop reserves the SQLite writer before CanCreate. A timed-out
// upload can therefore finish before its retry, but never between this
// lookup and the insert. Sync imports and copies use NewAttachment directly.
func taskTraceUploadedImage(s *xorm.Session, a web.Auth, taskID int64, upload *AttachmentToUpload) (*TaskAttachment, error) {
	if !strings.HasPrefix(upload.Filename, "tasktrace-progress-") ||
		!taskTraceGeneratedImageName.MatchString(upload.Filename) ||
		!taskTraceTeamEnabled() || db.Type() != schemas.SQLITE || a.GetID() <= 0 {
		return nil, nil
	}

	// Use the same measured size and limit as files.CreateWithSession.
	size, err := upload.Reader.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, fmt.Errorf("measure uploaded image: %w", err)
	}
	if _, err := upload.Reader.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("rewind uploaded image: %w", err)
	}
	if size <= 0 {
		return nil, nil
	}
	if err := files.CheckSizeLimit(uint64(size)); err != nil {
		return nil, ErrTaskAttachmentIsTooLarge{Size: uint64(size)}
	}

	const batch = 16
	var after int64
	var digest string
	for {
		var rows []TaskAttachment
		err := s.Table("task_attachments").Alias("ta").
			Select("ta.id, ta.file_id").
			Join("INNER", []string{"files", "f"}, "f.id = ta.file_id").
			Where("ta.task_id = ? AND ta.created_by_id = ? AND ta.task_trace_restricted = ?", taskID, a.GetID(), false).
			And("f.created_by_id = ? AND f.name = ? AND f.size = ? AND f.mime LIKE ?", a.GetID(), upload.Filename, size, "image/%").
			And("ta.id > ?", after).Asc("ta.id").Limit(batch).Find(&rows)
		if err != nil {
			return nil, fmt.Errorf("find uploaded image: %w", err)
		}
		if len(rows) == 0 {
			return nil, nil
		}
		// A new UUID normally has no matches. Only read bytes on a retry.
		if digest == "" {
			canRead, _, err := (&TaskAttachment{TaskID: taskID}).CanRead(s, a)
			if err != nil {
				return nil, err
			}
			if !canRead {
				return nil, ErrGenericForbidden{}
			}
			var actual uint64
			digest, actual, err = taskTraceTeamCopyAttachment(io.Discard, upload.Reader)
			if err != nil {
				return nil, fmt.Errorf("read uploaded image: %w", err)
			}
			if _, err := upload.Reader.Seek(0, io.SeekStart); err != nil {
				return nil, fmt.Errorf("rewind uploaded image: %w", err)
			}
			if actual != uint64(size) {
				return nil, fmt.Errorf("uploaded image changed during comparison")
			}
		}
		for _, row := range rows {
			file := &files.File{ID: row.FileID}
			if err := file.LoadFileByID(); err != nil {
				if files.IsErrFileDoesNotExist(err) {
					continue
				}
				return nil, err
			}
			hash, actual, readErr := taskTraceTeamCopyAttachment(io.Discard, io.LimitReader(file.File, size+1))
			closeErr := file.File.Close()
			if readErr != nil {
				return nil, fmt.Errorf("read stored image: %w", readErr)
			}
			if closeErr != nil {
				return nil, fmt.Errorf("close stored image: %w", closeErr)
			}
			if actual != uint64(size) || hash != digest {
				continue
			}
			saved := &TaskAttachment{
				ID:     row.ID,
				TaskID: taskID,
			}
			if err := saved.ReadOne(s, a); err != nil {
				return nil, err
			}
			return saved, nil
		}
		if len(rows) < batch {
			return nil, nil
		}
		after = rows[len(rows)-1].ID
	}
}

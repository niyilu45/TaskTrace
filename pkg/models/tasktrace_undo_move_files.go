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
	"code.vikunja.io/api/pkg/files"
	"xorm.io/xorm"
)

// File IDs created by the drag, keyed to the receiving local task. Reused
// attachments (including identical pre-existing images) never enter this map.
type taskTraceUndoMoveFiles map[int64]int64

// Run after the undo group has been removed, in the same transaction. The
// outgoing checklist and the journal would otherwise reference the copies
// being undone. Never remove bytes before commit: the ordinary image cleaner
// will recheck the detached file, its creation time and all other references.
func (copies taskTraceUndoMoveFiles) detach(s *xorm.Session, actor int64) error {
	if len(copies) == 0 {
		return nil
	}
	_, published, err := taskTraceCleanupBindings()
	if err != nil {
		return err
	}
	drafts, err := taskTraceCleanupDraftReferences()
	if err != nil {
		return err
	}
	for id, task := range copies {
		var link TaskAttachment
		found, err := s.Where("file_id = ? AND task_id = ? AND created_by_id = ?", id, task, actor).Get(&link)
		if err != nil {
			return err
		}
		if !found || published[link.ID] {
			continue
		}
		used, err := taskTraceImageReferenced(s, link.ID)
		if err != nil {
			return err
		}
		if used {
			continue
		}
		if drafts[link.ID] {
			// This is still a private draft. Leaving a detached copy listed
			// on the task would turn it into a standalone shared attachment.
			return ErrTaskTraceUndoConflict{"目标任务的未保存草稿正在使用这张图片，请先保存或放弃草稿，再撤销移动。"} //nolint:gosmopolitan // Localized TaskTrace undo message.
		}
		var file files.File
		found, err = s.ID(id).Get(&file)
		if err != nil {
			return err
		}
		if !found || file.Created.IsZero() {
			continue
		}
		pending := taskTraceImageCleanupPending{FileID: id, AttachmentIDs: []int64{link.ID}, TaskIDs: []int64{task}, RetiredCreated: file.Created}
		if err := taskTraceTeamWriteJSON(taskTraceImageCleanupPendingPath(id), &pending); err != nil {
			return err
		}
		if _, err := s.ID(link.ID).Delete(&TaskAttachment{}); err != nil {
			return err
		}
	}
	return nil
}

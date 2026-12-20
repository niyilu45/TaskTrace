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
	"strings"

	"github.com/google/uuid"
	"xorm.io/xorm"
)

// A local row number and a second-resolution creation time can be identical
// on two computers used by the same person. Assign an identity before the row
// is visible to either sync or undo. This only runs for authorized requests;
// imported events and existing daily revisions already have their own IDs.
func (tc *TaskComment) assignSharedCommentIdentity(s *xorm.Session) error {
	if !taskTraceTeamEnabled() || taskTraceTeamIsOutstanding(tc.Comment) {
		return nil
	}
	if _, day := taskTraceProgressVersionHeading(tc.Comment); day != "" {
		return nil
	}
	if marker, ok := taskTraceTeamReadMarker(tc.Comment); ok && marker.Editor == "" && taskTraceTeamMembersEqual(marker.Author, tc.Author.Username) {
		return nil
	}
	shared, err := taskTraceCommentOnTeamTask(s, tc.TaskID)
	if err != nil || !shared {
		return err
	}
	// Pasted HTML must not assign a new discussion to someone else.
	body := taskTraceTeamMarker.ReplaceAllString(tc.Comment, "")
	tc.Comment = taskTraceTeamAddMarker(body, uuid.NewString(), tc.Author.Username)
	return nil
}

// A rich-text editor can strip the hidden marker or paste one from another
// comment. Use the saved identity (including authorship) before the replay
// and digest checks so a repeated PUT of the same text is still a no-op.
func (tc *TaskComment) preserveSharedCommentIdentity(s *xorm.Session, saved *TaskComment) error {
	if !taskTraceTeamEnabled() {
		return nil
	}
	marker := taskTraceTeamMarker.FindString(taskTraceTeamWithoutQuotedMarkers(saved.Comment))
	if marker == "" && !taskTraceTeamMarker.MatchString(tc.Comment) {
		return nil
	}
	if marker != "" && strings.HasSuffix(tc.Comment, marker) && strings.Count(tc.Comment, "<!--tasktrace-team:") == 1 {
		return nil
	}
	if taskTraceTeamIsOutstanding(saved.Comment) {
		return nil
	}
	shared, err := taskTraceCommentOnTeamTask(s, saved.TaskID)
	if err != nil || !shared {
		return err
	}
	tc.Comment = taskTraceTeamMarker.ReplaceAllString(tc.Comment, "") + marker
	return nil
}

func taskTraceCommentOnTeamTask(s *xorm.Session, taskID int64) (bool, error) {
	state, err := taskTraceTeamLoadState()
	if err != nil {
		return false, err
	}
	// A new child can belong to a share before receiving its first node ID.
	binding, err := taskTraceTeamLocalBinding(s, &state, taskID)
	return binding != nil, err
}

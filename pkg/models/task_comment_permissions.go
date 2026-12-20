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
	"net/http"
	"strings"

	"code.vikunja.io/api/pkg/web"
	"xorm.io/xorm"
)

// CanRead checks if a user can read a comment
func (tc *TaskComment) CanRead(s *xorm.Session, a web.Auth) (bool, int, error) {
	t := Task{ID: tc.TaskID}
	return t.CanRead(s, a)
}

type errTaskTraceOutstandingReadOnly struct{}

func (errTaskTraceOutstandingReadOnly) Error() string {
	return "cannot change a read-only shared outstanding item"
}

//nolint:gosmopolitan // The local clients display this message directly.
func (e errTaskTraceOutstandingReadOnly) HTTPError() web.HTTPError {
	return web.HTTPError{HTTPCode: http.StatusForbidden, Code: 4036, Message: "要修改的遗留事项是只读的，请联系任务所属人开放该条目的写权限。"}
}

// An editor sends the entire checklist, even when changing only one item.
// Match the sync format, which excludes personal priority and normalizes
// historical completion metadata, before deciding if a protected item changed.
func (access *taskTraceTeamWriteAccess) checkList(before, after string) error {
	if (len(access.readOnly) == 0 && len(access.writableItems) == 0) || before == after {
		return nil
	}
	oldItems, oldOrder := taskTraceTeamOutstandingItems(before)
	newItems, newOrder := taskTraceTeamOutstandingItems(after)
	protected := access.readOnly
	if len(access.writableItems) > 0 {
		protected = make(map[string]bool)
		index := 0
		for _, id := range oldOrder {
			if !access.writableItems[id] {
				protected[id] = true
			}
			if _, kept := newItems[id]; kept {
				if index >= len(newOrder) || newOrder[index] != id {
					return errTaskTraceOutstandingReadOnly{}
				}
				index++
			}
		}
		if index != len(newOrder) {
			return errTaskTraceOutstandingReadOnly{}
		}
	}
	for id := range protected {
		old, existed := oldItems[id]
		next, exists := newItems[id]
		if existed != exists {
			return errTaskTraceOutstandingReadOnly{}
		}
		field := "outstanding:" + id
		if old != next && taskTraceTeamCanonicalFieldValue(TaskTraceTeamTask{}, field, old) != taskTraceTeamCanonicalFieldValue(TaskTraceTeamTask{}, field, next) {
			return errTaskTraceOutstandingReadOnly{}
		}
	}
	return nil
}

func (m taskTraceTeamMarkerValue) writer() string {
	if editor := strings.TrimSpace(m.Editor); editor != "" {
		return editor
	}
	return m.Author
}

func (tc *TaskComment) canUserModifyTaskComment(s *xorm.Session, a web.Auth, deleting bool) (bool, error) {
	var access taskTraceTeamWriteAccess
	t := Task{ID: tc.TaskID}
	canWrite, err := t.canWriteWithAccess(s, a, &access)
	if err != nil || (!canWrite && (deleting || len(access.writableItems) == 0)) {
		return false, err
	}

	saved := &TaskComment{ID: tc.ID, TaskID: tc.TaskID}
	if err := getTaskCommentSimple(s, saved); err != nil {
		return false, err
	}

	// A replica stores imported comments under the local account. Use the
	// saved marker, never the submitted body, to identify the actual writer.
	// A correction keeps its original progress author but belongs to its editor.
	own := a.GetID() == saved.AuthorID
	if access.shared && !access.owner {
		if marker, marked := taskTraceTeamReadMarker(saved.Comment); marked && !taskTraceTeamIsOutstanding(saved.Comment) {
			writer := marker.writer()
			own = writer != "" && taskTraceTeamMembersEqual(writer, access.actor)
		}
	}

	// Another writer may edit only the current shared list. This exception
	// does not allow deleting comments or replacing the list with prose.
	if !canWrite || (!own && !access.owner) {
		if deleting || !access.shared || !taskTraceTeamIsOutstanding(tc.Comment) {
			return false, nil
		}
		current, err := taskTraceReadOutstanding(s, tc.TaskID)
		if err != nil || current.comment == nil || current.comment.ID != tc.ID || !taskTraceTeamIsOutstanding(current.original) {
			return false, err
		}
	}
	if !canWrite {
		// Item grants apply only to existing entries of the canonical list.
		// Never accept a new list, free-form comment, or additional markup.
		list, err := taskTraceParseOutstanding([]*TaskComment{tc})
		if err != nil || list.comment == nil || taskTraceValidateItemIDs(list.items) != nil ||
			taskTraceTeamCanonicalHTML(tc.Comment, nil) != taskTraceTeamCanonicalHTML(list.render(), nil) {
			return false, err
		}
	}
	next := tc.Comment
	if deleting {
		next = ""
	}
	if err := access.checkList(saved.Comment, next); err != nil {
		return false, err
	}
	return true, nil
}

// CanDelete checks if a user can delete a comment
func (tc *TaskComment) CanDelete(s *xorm.Session, a web.Auth) (bool, error) {
	can, err := tc.canUserModifyTaskComment(s, a, true)
	tc.recordOutstandingActivity = can && err == nil
	return can, err
}

// CanUpdate checks if a user can update a comment
func (tc *TaskComment) CanUpdate(s *xorm.Session, a web.Auth) (bool, error) {
	can, err := tc.canUserModifyTaskComment(s, a, false)
	tc.recordOutstandingActivity = can && err == nil
	return can, err
}

// CanCreate checks if a user can create a new comment
func (tc *TaskComment) CanCreate(s *xorm.Session, a web.Auth) (bool, error) {
	var access taskTraceTeamWriteAccess
	t := Task{ID: tc.TaskID}
	can, err := t.canWriteWithAccess(s, a, &access)
	if can && err == nil && len(access.readOnly) > 0 && taskTraceTeamIsOutstanding(tc.Comment) {
		// A retry may already have committed the same list.
		var current *taskTraceOutstandingList
		current, err = taskTraceReadOutstanding(s, tc.TaskID)
		if err == nil {
			err = access.checkList(current.original, tc.Comment)
		}
		can = err == nil
	}
	tc.recordOutstandingActivity = can && err == nil
	return can, err
}

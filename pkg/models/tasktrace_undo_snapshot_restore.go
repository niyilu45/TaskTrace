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
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"code.vikunja.io/api/pkg/events"
	"code.vikunja.io/api/pkg/user"
	"code.vikunja.io/api/pkg/web"
	"golang.org/x/net/html"
	"xorm.io/builder"
	"xorm.io/xorm"
)

func restoreTaskTraceUndo(s *xorm.Session, a web.Auth, payload string, group ...*TaskTraceUndo) ([]int64, error) {
	snap := &taskTraceUndoCapture{}
	if err := json.Unmarshal([]byte(payload), snap); err != nil {
		return nil, err
	}
	if snap.Version != 1 || snap.TaskID < 1 {
		return nil, ErrTaskTraceUndoConflict{"无法识别这条撤销记录。"}
	}
	if snap.ActorID != a.GetID() {
		return nil, ErrGenericForbidden{}
	}
	if snap.Barrier != "" {
		return nil, ErrTaskTraceUndoConflict{snap.Barrier}
	}
	if snap.Kind == "priority" {
		return snap.restorePriority(s, a)
	}
	if snap.Kind == "hide" {
		return snap.restoreLocalView(s, a)
	}
	removed, err := snap.prepareChecklistUndo(s)
	if err != nil {
		return nil, err
	}
	var reverse *TaskTraceOutstandingMove
	if snap.Kind == "outstanding" && snap.OutstandingID != "" {
		reverse = &TaskTraceOutstandingMove{
			TaskID:       snap.OtherTaskID,
			TargetTaskID: snap.TaskID,
			ItemID:       snap.OutstandingID,
			undoScope:    &snap.MoveScope,
		}
		allowed, err := reverse.CanCreate(s, a)
		if err := taskTraceUndoRequire(allowed, err); err != nil {
			return nil, err
		}
	} else if err := snap.checkPermissions(s, a); err != nil {
		return nil, err
	}
	if err := snap.checkItemLocations(a, reverse); err != nil {
		return nil, err
	}
	if err := snap.lockScope(s); err != nil {
		return nil, err
	}
	current, err := snap.readState(s)
	if err != nil {
		return nil, err
	}
	if reverse != nil && reverse.TaskID != reverse.TargetTaskID && len(group) != 0 {
		group[0].reversals = append(group[0].reversals, reverse)
		if err := snap.restoreTransfer(s, a, current, reverse); err != nil {
			return nil, err
		}
	}
	if err := snap.validateCurrent(current, reverse); err != nil {
		return nil, err
	}
	if err := snap.validateRestoreReferences(s, a); err != nil {
		return nil, err
	}
	// Sync must distinguish undo of a published addition from a stale client
	// that simply has not seen it yet.
	if err := taskTraceQueueItemRemovals(s, snap.TaskID, removed); err != nil {
		return nil, err
	}
	if snap.Kind == "task" {
		if err := snap.restoreTaskFields(s, a); err != nil {
			return nil, err
		}
	}
	// Restore all recorded parts within this transaction. Hierarchy validation
	// runs after the complete graph is back in place; a failure rolls it all back.
	for _, name := range snap.Parts {
		if err := taskTraceUndoReplaceRows(s, name, current.Parts[name], snap.Before.Parts[name]); err != nil {
			return nil, err
		}
	}
	if reverse != nil {
		if err := snap.finishTransfer(s, reverse, group); err != nil {
			return nil, err
		}
	}
	return snap.finishRestore(s, a)
}

func (snap *taskTraceUndoCapture) restorePriority(s *xorm.Session, a web.Auth) ([]int64, error) {
	value := &TaskTracePersonalPriority{TaskID: snap.TaskID, OutstandingID: snap.OutstandingID}
	can, err := value.CanUpdate(s, a)
	if err = taskTraceUndoRequire(can, err); err != nil {
		return nil, err
	}
	current, err := taskTracePersonalPriorityValue(s, snap.TaskID, snap.OutstandingID)
	if err != nil {
		return nil, err
	}
	if current != taskTraceUndoInt(snap.After.Task, "Priority") {
		return nil, taskTraceUndoConflict()
	}
	value.Priority = taskTraceUndoInt(snap.Before.Task, "Priority")
	if err := value.Update(s, a); err != nil {
		return nil, err
	}
	return []int64{snap.TaskID}, nil
}

func (snap *taskTraceUndoCapture) validateCurrent(current taskTraceUndoState, reverse *TaskTraceOutstandingMove) error {
	if snap.Kind == "task" {
		if snap.Method == "update" {
			if current.Task == nil {
				return taskTraceUndoConflict()
			}
			for _, field := range snap.Fields {
				if bytes.Equal(current.Task[field], snap.After.Task[field]) {
					continue
				}
				if field != "Description" {
					return taskTraceUndoConflict()
				}
				merged, ok := taskTraceUndoText(taskTraceUndoString(snap.Before.Task, field),
					taskTraceUndoString(snap.After.Task, field), taskTraceUndoString(current.Task, field), taskTracePlanParagraphs)
				if !ok {
					return taskTraceUndoConflict()
				}
				raw, err := json.Marshal(merged)
				if err != nil {
					return err
				}
				snap.Before.Task[field] = raw
			}
		} else if !taskTraceUndoSame("task", []taskTraceUndoRow{current.Task}, []taskTraceUndoRow{snap.After.Task}) {
			return taskTraceUndoConflict()
		}
	}
	if slices.Contains(snap.Parts, "positions") {
		snap.limitPositions(&current)
	}
	if reverse != nil && reverse.TaskID == reverse.TargetTaskID && !taskTraceUndoSame("comments", current.Parts["comments"], snap.After.Parts["comments"]) {
		if err := snap.restoreItemOrder(current); err != nil {
			return err
		}
	}
	// Sync compacts the empty source checklist after its last item moves.
	// Accept only that exact missing placeholder. All nonempty rows, added
	// comments, task IDs and destination changes must still compare exactly.
	if reverse != nil && reverse.TaskID != reverse.TargetTaskID {
		expected := snap.After.Parts["comments"]
		if len(expected) == len(current.Parts["comments"])+1 {
			empty := (&taskTraceOutstandingList{}).render()
			snap.After.Parts["comments"] = slices.DeleteFunc(expected, func(row taskTraceUndoRow) bool {
				return taskTraceUndoInt(row, "TaskID") == snap.TaskID && taskTraceUndoString(row, "Comment") == empty
			})
		}
	}
	for _, name := range append(append([]string{}, snap.Parts...), snap.Guards...) {
		if !taskTraceUndoSame(name, current.Parts[name], snap.After.Parts[name]) {
			return taskTraceUndoConflict()
		}
	}
	return nil
}

func (snap *taskTraceUndoCapture) restoreTaskFields(s *xorm.Session, a web.Auth) error {
	switch snap.Method {
	case "create":
		// Delete only the live task. Attachments, comments and other dependencies
		// remain in the existing trash retention period, never hard-deleted here.
		task := &Task{ID: snap.TaskID}
		if err := task.Delete(s, a); err != nil {
			return err
		}
	case "delete":
		if err := taskTraceUndoUpdateTask(s, snap.TaskID, taskTraceUndoRow{"DeletedAt": snap.Before.Task["DeletedAt"]}); err != nil {
			return err
		}
		for _, row := range snap.Before.Parts["subtree_tasks"] {
			if err := taskTraceUndoUpdateTask(s, taskTraceUndoInt(row, "ID"), taskTraceUndoRow{"DeletedAt": row["DeletedAt"]}); err != nil {
				return err
			}
		}
	case "update":
		if err := taskTraceUndoUpdateTask(s, snap.TaskID, snap.Before.Task); err != nil {
			return err
		}
	}
	return nil
}

func (snap *taskTraceUndoCapture) finishRestore(s *xorm.Session, a web.Auth) ([]int64, error) {
	if snap.Kind == "move" || snap.Kind == "relation" || (snap.Kind == "task" && snap.Method == "delete") {
		ids := snap.scopeTaskIDs()
		if snap.OtherTaskID > 0 {
			ids = append(ids, snap.OtherTaskID)
		}
		for _, id := range ids {
			if err := taskTraceUndoValidateHierarchy(s, id); err != nil {
				return nil, err
			}
		}
	}
	ids := snap.scopeTaskIDs()
	if snap.OtherTaskID > 0 && snap.OtherTaskID != snap.TaskID {
		ids = append(ids, snap.OtherTaskID)
	}
	for _, id := range ids {
		task := &Task{}
		exists, err := s.ID(id).Get(task)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		events.DispatchOnCommit(s, &TaskUpdatedEvent{Task: task, Doer: doerFromAuth(s, a)})
		if err = updateProjectLastUpdated(s, &Project{ID: task.ProjectID}); err != nil {
			return nil, err
		}
	}
	for _, name := range snap.Parts {
		if name != "positions" {
			continue
		}
		positions := []*TaskPosition{}
		for _, row := range snap.Before.Parts[name] {
			position := &TaskPosition{}
			if err := taskTraceUndoSetBean(row, position); err != nil {
				return nil, err
			}
			positions = append(positions, position)
		}
		events.DispatchOnCommit(s, &TaskPositionsRecalculatedEvent{NewTaskPositions: positions})
	}
	return ids, nil
}

// A removal can be undone only at the same location. Restoring the old
// checklist after a peer has already moved its item would create a duplicate.
func (snap *taskTraceUndoCapture) restoredItemIDs() []string {
	if snap.Kind != "comment" || len(snap.Before.Parts["comments"]) != 1 {
		return nil
	}
	body := taskTraceUndoString(snap.Before.Parts["comments"][0], "Comment")
	if !strings.Contains(body, taskTraceOutstandingHeading) && !strings.Contains(body, taskTraceOutstandingTypeAttribute) {
		return nil
	}
	_, ids := taskTraceTeamOutstandingItems(body)
	if len(snap.After.Parts["comments"]) == 1 {
		remaining, _ := taskTraceTeamOutstandingItems(taskTraceUndoString(snap.After.Parts["comments"][0], "Comment"))
		ids = slices.DeleteFunc(ids, func(id string) bool {
			_, kept := remaining[id]
			return kept
		})
	}
	return ids
}

// Check only the affected routes. A concurrent note edit is safe: the reverse
// transfer will carry it back. A newer move or deletion must not be overwritten.
func (snap *taskTraceUndoCapture) checkItemLocations(a web.Auth, reverse *TaskTraceOutstandingMove) error {
	if !taskTraceTeamEnabled() {
		return nil
	}
	taskID, items := snap.TaskID, snap.restoredItemIDs()
	if reverse != nil && reverse.TaskID != reverse.TargetTaskID {
		taskID, items = reverse.TaskID, []string{reverse.ItemID}
	}
	if len(items) == 0 {
		return nil
	}
	state, err := taskTraceTeamLoadState()
	if err != nil {
		return err
	}
	actor, err := user.GetFromAuth(a)
	if err != nil {
		return err
	}
	for i := range state.Bindings {
		binding := &state.Bindings[i]
		node := taskTraceTeamNodeForTask(binding, taskID)
		if node == "" {
			continue
		}
		var manifest TaskTraceTeamManifest
		// Permission has already been checked. Do not prevent an offline
		// owner from undoing a local action when the share is unreachable.
		if taskTraceTeamReadBindingManifest(binding, actor.Username, &manifest) != nil {
			continue
		}
		for _, id := range items {
			if reverse != nil && taskTraceTeamBaseValue(binding.Base[node], "outstanding:"+id) == "" {
				// The initial move has not been published yet.
				continue
			}
			if _, moved := manifest.ItemRoutes[taskTraceTeamPermissionKey(node, id)]; moved {
				return taskTraceUndoConflict()
			}
			if reverse != nil && manifest.AcceptedFields[taskTraceRemovalCheckpoint(binding.ShareID, node, id)] == "removed" {
				return taskTraceUndoConflict()
			}
		}
	}
	return nil
}

func taskTraceUndoRequire(can bool, err error) error {
	if err != nil {
		return err
	}
	if !can {
		return ErrGenericForbidden{}
	}
	return nil
}
func taskTraceUndoTaskWrite(s *xorm.Session, a web.Auth, id int64) error {
	task := &Task{ID: id}
	can, err := task.CanUpdate(s, a)
	return taskTraceUndoRequire(can, err)
}

// A collaborator can delete a comment and then restore it. On another
// device the shared revision survives but its local row ID may change.
// Only try this after lookup by ID failed. Recheck permissions against
// the live row, then let validateCurrent compare the full original body,
// author, creation time and reactions with the locked database snapshot.
func (snap *taskTraceUndoCapture) reconnectComment(s *xorm.Session, missing error) error {
	rows := snap.After.Parts["comments"]
	if len(rows) != 1 || taskTraceUndoInt(rows[0], "ID") != snap.CommentID ||
		taskTraceUndoInt(rows[0], "TaskID") != snap.TaskID {
		return missing
	}
	body := taskTraceUndoString(rows[0], "Comment")
	marker, ok := taskTraceTeamReadMarker(body)
	if !ok || taskTraceTeamIsOutstanding(body) || taskTraceActivityItem(body) != "" {
		return missing
	}
	if len(snap.Before.Parts["reactions"]) != 0 || len(snap.After.Parts["reactions"]) != 0 {
		return taskTraceUndoConflict()
	}
	var candidates []TaskComment
	if err := s.Cols("id", "comment").Where("task_id = ? AND comment LIKE ?", snap.TaskID, "%<!--tasktrace-team:%").Find(&candidates); err != nil {
		return fmt.Errorf("locate restored shared comment: %w", err)
	}
	var found int64
	for _, row := range candidates {
		current, marked := taskTraceTeamReadMarker(row.Comment)
		if !marked || current.ID != marker.ID {
			continue
		}
		if found != 0 || current != marker || row.Comment != body {
			return taskTraceUndoConflict()
		}
		found = row.ID
	}
	if found == 0 {
		return taskTraceUndoConflict()
	}
	id := json.RawMessage(strconv.FormatInt(found, 10))
	for _, row := range snap.Before.Parts["comments"] {
		if taskTraceUndoInt(row, "ID") != snap.CommentID || taskTraceUndoInt(row, "TaskID") != snap.TaskID {
			return taskTraceUndoConflict()
		}
		row["ID"] = id
	}
	snap.CommentID = found
	rows[0]["ID"] = id
	return nil
}

func (snap *taskTraceUndoCapture) checkPermissions(s *xorm.Session, a web.Auth) error {
	switch snap.Kind {
	case "task":
		if snap.Method == "delete" {
			for _, id := range snap.scopeTaskIDs() {
				row, err := taskTraceUndoReadTask(s, id)
				if err != nil {
					return err
				}
				if row == nil {
					return taskTraceUndoConflict()
				}
				project := &Project{ID: taskTraceUndoInt(row, "ProjectID")}
				can, err := project.CanWrite(s, a)
				if err = taskTraceUndoRequire(can, err); err != nil {
					return err
				}
				can, err = taskTraceTeamCanWriteLocalTask(a, id, s)
				if err = taskTraceUndoRequire(can, err); err != nil {
					return err
				}
			}
		} else if err := taskTraceUndoTaskWrite(s, a, snap.TaskID); err != nil {
			return err
		}
	case "comment":
		// Authorize the actual inverse operation. Checking an update with
		// an empty body would treat every protected sibling as deleted and
		// miss a revoked grant on the very item being restored.
		comment := &TaskComment{ID: snap.CommentID, TaskID: snap.TaskID}
		check := comment.CanDelete
		if snap.Method != "create" {
			if len(snap.Before.Parts["comments"]) != 1 {
				return taskTraceUndoConflict()
			}
			row := snap.Before.Parts["comments"][0]
			comment.Comment = taskTraceUndoString(row, "Comment")
			if snap.Method == "delete" {
				if taskTraceUndoInt(row, "AuthorID") != a.GetID() {
					return ErrGenericForbidden{}
				}
				can, err := comment.CanCreate(s, a)
				return taskTraceUndoRequire(can, err)
			}
			check = comment.CanUpdate
		}
		can, err := check(s, a)
		if IsErrTaskCommentDoesNotExist(err) {
			if err := snap.reconnectComment(s, err); err != nil {
				return err
			}
			comment.ID = snap.CommentID
			can, err = check(s, a)
		}
		return taskTraceUndoRequire(can, err)
	case "outstanding":
		if err := taskTraceUndoTaskWrite(s, a, snap.TaskID); err != nil {
			return err
		}
		if err := taskTraceUndoTaskWrite(s, a, snap.OtherTaskID); err != nil {
			return err
		}
	case "move":
		if err := taskTraceUndoTaskWrite(s, a, snap.TaskID); err != nil {
			return err
		}
		ids := map[int64]bool{}
		for _, rows := range [][]taskTraceUndoRow{snap.Before.Parts["relations"], snap.After.Parts["relations"]} {
			for _, row := range rows {
				ids[taskTraceUndoInt(row, "TaskID")] = true
				ids[taskTraceUndoInt(row, "OtherTaskID")] = true
			}
		}
		for id := range ids {
			if err := taskTraceUndoTaskWrite(s, a, id); err != nil {
				return err
			}
		}
	case "relation":
		relation := &TaskRelation{TaskID: snap.TaskID, OtherTaskID: snap.OtherTaskID, RelationKind: snap.RelationKind}
		var can bool
		var err error
		if snap.Method == "delete" {
			can, err = relation.CanCreate(s, a)
		} else {
			can, err = relation.CanDelete(s, a)
		}
		if err = taskTraceUndoRequire(can, err); err != nil {
			return err
		}
	case "position":
		pos := &TaskPosition{TaskID: snap.TaskID, ProjectViewID: snap.ViewID}
		can, err := pos.CanUpdate(s, a)
		if err = taskTraceUndoRequire(can, err); err != nil {
			return err
		}
	default:
		return ErrTaskTraceUndoConflict{"这类操作暂不支持撤销。"}
	}
	// Check views again even if the original action had permission. A deleted or
	// newly private view must never be resurrected just by replaying old positions.
	views := map[int64]bool{}
	for _, rows := range [][]taskTraceUndoRow{snap.Before.Parts["positions"], snap.Before.Parts["buckets"]} {
		for _, row := range rows {
			views[taskTraceUndoInt(row, "ProjectViewID")] = true
		}
	}
	for id := range views {
		view, err := GetProjectViewByID(s, id)
		if err != nil {
			return err
		}
		can, _, err := view.CanRead(s, a)
		if err = taskTraceUndoRequire(can, err); err != nil {
			return err
		}
	}
	return nil
}

func taskTraceUndoColumns(s *xorm.Session, bean any, row taskTraceUndoRow) (map[string]any, error) {
	if err := taskTraceUndoSetBean(row, bean); err != nil {
		return nil, err
	}
	table, err := s.Engine().TableInfo(bean)
	if err != nil {
		return nil, err
	}
	value := reflect.Indirect(reflect.ValueOf(bean))
	columns := map[string]any{}
	for _, column := range table.Columns() {
		if _, exists := row[column.FieldName]; !exists {
			continue
		}
		field := value.FieldByIndex(column.FieldIndex).Interface()
		if column.IsDeleted {
			if date, ok := field.(time.Time); ok && date.IsZero() {
				columns[column.Name] = nil
				continue
			}
		}
		columns[column.Name] = field
	}
	return columns, nil
}
func taskTraceUndoUpdateTask(s *xorm.Session, id int64, row taskTraceUndoRow) error {
	columns, err := taskTraceUndoColumns(s, &Task{}, row)
	if err != nil {
		return err
	}
	// Keys come exclusively from the internal task snapshot, never a client body.
	delete(columns, "id")
	columns["updated"] = time.Now()
	changed, err := s.Table(&Task{}).Unscoped().Where("id = ?", id).Update(columns)
	if err != nil {
		return err
	}
	if changed != 1 {
		return taskTraceUndoConflict()
	}
	return nil
}
func taskTraceUndoRowCondition(kind string, row taskTraceUndoRow) builder.Cond {
	switch kind {
	case "positions", "buckets":
		return builder.Eq{"task_id": taskTraceUndoInt(row, "TaskID"), "project_view_id": taskTraceUndoInt(row, "ProjectViewID")}
	case "favorites":
		return builder.Eq{"entity_id": taskTraceUndoInt(row, "EntityID"), "user_id": taskTraceUndoInt(row, "UserID"), "kind": taskTraceUndoInt(row, "Kind")}
	default:
		return builder.Eq{"id": taskTraceUndoInt(row, "ID")}
	}
}
func taskTraceUndoReplaceRows(s *xorm.Session, kind string, current, before []taskTraceUndoRow) error {
	if kind == "legacy" {
		return nil
	}
	bean := taskTraceUndoBean(kind)
	if bean == nil {
		return fmt.Errorf("unknown undo part %q", kind)
	}
	oldRows := map[string]taskTraceUndoRow{}
	desired := map[string]taskTraceUndoRow{}
	for _, row := range current {
		oldRows[taskTraceUndoRowKey(kind, row)] = row
	}
	for _, row := range before {
		desired[taskTraceUndoRowKey(kind, row)] = row
	}
	keys := []string{}
	for key := range oldRows {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		row := oldRows[key]
		if next, exists := desired[key]; exists {
			if taskTraceUndoSame(kind, []taskTraceUndoRow{row}, []taskTraceUndoRow{next}) {
				continue
			}
			columns, err := taskTraceUndoColumns(s, taskTraceUndoBean(kind), next)
			if err != nil {
				return err
			}
			if kind == "comments" {
				columns["updated"] = time.Now()
			}
			if _, err = s.Table(bean).Where(taskTraceUndoRowCondition(kind, row)).Update(columns); err != nil {
				return err
			}
		} else {
			if kind == "comments" {
				if err := taskTraceRecordProgressRemoval(s, taskTraceUndoInt(row, "TaskID"), taskTraceUndoString(row, "Comment"), false); err != nil {
					return err
				}
			}
			if _, err := s.Where(taskTraceUndoRowCondition(kind, row)).Delete(bean); err != nil {
				return err
			}
		}
	}
	for _, row := range before {
		if _, exists := oldRows[taskTraceUndoRowKey(kind, row)]; exists {
			continue
		}
		next := taskTraceUndoBean(kind)
		if err := taskTraceUndoSetBean(row, next); err != nil {
			return err
		}
		if comment, ok := next.(*TaskComment); ok {
			comment.Updated = time.Now()
		}
		if _, err := s.NoAutoTime().Insert(next); err != nil {
			return err
		}
		if comment, ok := next.(*TaskComment); ok {
			if err := taskTraceUndoProgressArchive(s, comment); err != nil {
				return err
			}
		}
	}
	return nil
}

func (snap *taskTraceUndoCapture) validateRestoreReferences(s *xorm.Session, a web.Auth) error {
	restoringTask := int64(0)
	if snap.Kind == "task" && snap.Method == "delete" {
		restoringTask = snap.TaskID
	}
	if description := taskTraceUndoString(snap.Before.Task, "Description"); description != "" {
		if err := taskTraceUndoValidateImages(s, a, description, restoringTask, snap.SubtreeTaskIDs...); err != nil {
			return err
		}
	}
	if cover := taskTraceUndoInt(snap.Before.Task, "CoverImageAttachmentID"); cover > 0 {
		if err := taskTraceUndoValidateAttachment(s, a, snap.TaskID, cover, restoringTask, snap.SubtreeTaskIDs...); err != nil {
			return err
		}
	}
	for _, row := range snap.Before.Parts["subtree_tasks"] {
		id := taskTraceUndoInt(row, "ID")
		if err := taskTraceUndoValidateImages(s, a, taskTraceUndoString(row, "Description"), restoringTask, snap.SubtreeTaskIDs...); err != nil {
			return err
		}
		if cover := taskTraceUndoInt(row, "CoverImageAttachmentID"); cover > 0 {
			if err := taskTraceUndoValidateAttachment(s, a, id, cover, restoringTask, snap.SubtreeTaskIDs...); err != nil {
				return err
			}
		}
	}
	for _, row := range snap.Before.Parts["comments"] {
		if err := taskTraceUndoValidateImages(s, a, taskTraceUndoString(row, "Comment"), restoringTask, snap.SubtreeTaskIDs...); err != nil {
			return err
		}
	}
	// Undoing a legacy-list migration exposes the older progress notes again.
	for _, row := range snap.Before.Parts["legacy"] {
		if err := taskTraceUndoValidateImages(s, a, taskTraceUndoString(row, "Comment"), restoringTask, snap.SubtreeTaskIDs...); err != nil {
			return err
		}
	}
	if restoringTask > 0 {
		related := map[int64]bool{}
		for _, row := range snap.Before.Parts["relations"] {
			related[taskTraceUndoInt(row, "TaskID")] = true
			related[taskTraceUndoInt(row, "OtherTaskID")] = true
		}
		for id := range related {
			if id == restoringTask || slices.Contains(snap.SubtreeTaskIDs, id) {
				continue
			}
			task := &Task{ID: id}
			can, _, err := task.CanRead(s, a)
			if IsErrTaskDoesNotExist(err) {
				return ErrTaskTraceUndoConflict{"关联任务已被删除，无法恢复原有层级。"}
			}
			if err = taskTraceUndoRequire(can, err); err != nil {
				return err
			}
		}
		for _, row := range snap.Before.Parts["attachments"] {
			if err := taskTraceUndoValidateAttachment(s, a, taskTraceUndoInt(row, "TaskID"), taskTraceUndoInt(row, "ID"), restoringTask, snap.SubtreeTaskIDs...); err != nil {
				return err
			}
		}
	}
	for _, row := range snap.Before.Parts["buckets"] {
		bucket := &Bucket{}
		exists, err := s.ID(taskTraceUndoInt(row, "BucketID")).Get(bucket)
		if err != nil {
			return err
		}
		if !exists || bucket.ProjectViewID != taskTraceUndoInt(row, "ProjectViewID") {
			return ErrTaskTraceUndoConflict{"原任务分组已被删除或移动，无法安全撤销。"}
		}
	}
	for _, row := range snap.Before.Parts["assignees"] {
		assignee, err := user.GetUserByID(s, taskTraceUndoInt(row, "UserID"))
		if err != nil {
			return err
		}
		if restoringTask > 0 {
			project := &Project{ID: snap.ProjectID}
			can, _, err := project.CanRead(s, assignee)
			if err = taskTraceUndoRequire(can, err); err != nil {
				return err
			}
		} else {
			task := &Task{ID: snap.TaskID}
			can, _, err := task.CanRead(s, assignee)
			if err = taskTraceUndoRequire(can, err); err != nil {
				return err
			}
		}
	}
	return nil
}
func taskTraceUndoValidateImages(s *xorm.Session, a web.Auth, content string, restoringTask int64, restoringOthers ...int64) error {
	doc, err := html.Parse(strings.NewReader(content))
	if err != nil {
		return err
	}
	refs := map[string]bool{}
	taskTraceWalk(doc, func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "img" {
			refs[taskTraceMoveImageSource(n)] = true
		}
	})
	for src := range refs {
		parsed, err := url.Parse(src)
		if err != nil || parsed.IsAbs() || parsed.Host != "" {
			continue
		}
		match := taskTraceAttachmentPath.FindStringSubmatch(parsed.Path)
		if len(match) == 0 {
			continue
		}
		taskID, _ := strconv.ParseInt(match[1], 10, 64)
		attachmentID, _ := strconv.ParseInt(match[2], 10, 64)
		if err := taskTraceUndoValidateAttachment(s, a, taskID, attachmentID, restoringTask, restoringOthers...); err != nil {
			return err
		}
	}
	return nil
}
func taskTraceUndoValidateAttachment(s *xorm.Session, a web.Auth, taskID, attachmentID, restoringTask int64, restoringOthers ...int64) error {
	attachment := &TaskAttachment{TaskID: taskID, ID: attachmentID}
	if taskID != restoringTask && !slices.Contains(restoringOthers, taskID) {
		can, _, err := attachment.CanRead(s, a)
		if err = taskTraceUndoRequire(can, err); err != nil {
			return err
		}
	}
	if err := attachment.ReadOne(s, a); err != nil {
		return ErrTaskTraceUndoConflict{"原图片附件已不存在，无法恢复包含该图片的内容。"}
	}
	if err := attachment.File.LoadFileByID(); err != nil {
		return ErrTaskTraceUndoConflict{"原图片文件已不存在，无法恢复包含该图片的内容。"}
	}
	return attachment.File.File.Close()
}

func taskTraceUndoValidateHierarchy(s *xorm.Session, id int64) error {
	relations := []*TaskRelation{}
	if err := s.Where("relation_kind = ?", RelationKindParenttask).Find(&relations); err != nil {
		return err
	}
	parents := map[int64][]int64{}
	children := map[int64][]int64{}
	for _, relation := range relations {
		parents[relation.TaskID] = append(parents[relation.TaskID], relation.OtherTaskID)
		children[relation.OtherTaskID] = append(children[relation.OtherTaskID], relation.TaskID)
	}
	var span func(int64, map[int64][]int64, map[int64]bool) (int, error)
	span = func(current int64, graph map[int64][]int64, path map[int64]bool) (int, error) {
		if path[current] {
			return 0, ErrTaskTraceUndoConflict{"撤销会造成任务循环归属，操作已取消。"}
		}
		path[current] = true
		defer delete(path, current)
		depth := 1
		for _, next := range graph[current] {
			childDepth, err := span(next, graph, path)
			if err != nil {
				return 0, err
			}
			if childDepth+1 > depth {
				depth = childDepth + 1
			}
			if depth > MaxTaskHierarchyDepth {
				return 0, ErrTaskHierarchyDepth{}
			}
		}
		return depth, nil
	}
	above, err := span(id, parents, map[int64]bool{})
	if err != nil {
		return err
	}
	below, err := span(id, children, map[int64]bool{})
	if err != nil {
		return err
	}
	if above+below-1 > MaxTaskHierarchyDepth {
		return ErrTaskHierarchyDepth{}
	}
	return nil
}

// Follow the task-update lock order (task rows, then project views). Task moves
// already hold view locks in CanCreate and never change task rows, so they only
// take the shared view locks here. All snapshot reads additionally lock their rows.
func (snap *taskTraceUndoCapture) lockScope(s *xorm.Session) error {
	projects := map[int64]bool{}
	if snap.ProjectID > 0 {
		projects[snap.ProjectID] = true
	}
	ids := snap.scopeTaskIDs()
	if snap.OtherTaskID > 0 {
		ids = append(ids, snap.OtherTaskID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	if snap.Kind != "move" {
		for index, id := range ids {
			if id < 1 || (index > 0 && ids[index-1] == id) {
				continue
			}
			var task Task
			exists, err := lockingSession(s).Unscoped().ID(id).Get(&task)
			if err != nil {
				return err
			}
			if exists {
				projects[task.ProjectID] = true
			}
		}
	}
	projectIDs := []int64{}
	for id := range projects {
		projectIDs = append(projectIDs, id)
	}
	if len(projectIDs) > 0 {
		if _, err := lockProjectViewsForPositionUpdate(s, projectIDs...); err != nil {
			return err
		}
	}
	if snap.ViewID > 0 {
		if err := lockPositionsForViewUpdate(s, snap.ViewID); err != nil {
			return err
		}
	}
	return nil
}

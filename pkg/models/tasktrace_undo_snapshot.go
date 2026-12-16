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
	"net/http"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"code.vikunja.io/api/pkg/web"
	"xorm.io/builder"
	"xorm.io/xorm"
)

// ErrTaskTraceUndoConflict refuses an undo that would overwrite newer work.
type ErrTaskTraceUndoConflict struct{ Reason string }

func (e ErrTaskTraceUndoConflict) Error() string { return e.Reason }
func (e ErrTaskTraceUndoConflict) HTTPError() web.HTTPError {
	return web.HTTPError{HTTPCode: http.StatusConflict, Code: 4094, Message: e.Reason}
}
func taskTraceUndoConflict() error {
	return ErrTaskTraceUndoConflict{"内容已被其他操作修改，无法安全撤销。请刷新后检查。"}
}

type taskTraceUndoRow map[string]json.RawMessage
type taskTraceUndoState struct {
	Task  taskTraceUndoRow              `json:"task,omitempty"`
	Parts map[string][]taskTraceUndoRow `json:"parts"`
}
type taskTraceUndoCapture struct {
	Version        int                `json:"version"`
	Kind           string             `json:"kind"`
	OutstandingID  string             `json:"outstanding_id,omitempty"`
	MoveScope      string             `json:"move_scope,omitempty"`
	MoveFileIDs    []int64            `json:"move_file_ids,omitempty"`
	Method         string             `json:"method"`
	TaskID         int64              `json:"task_id"`
	SubtreeTaskIDs []int64            `json:"subtree_task_ids,omitempty"`
	OtherTaskID    int64              `json:"other_task_id,omitempty"`
	ProjectID      int64              `json:"project_id,omitempty"`
	CommentID      int64              `json:"comment_id,omitempty"`
	ViewID         int64              `json:"view_id,omitempty"`
	ActorID        int64              `json:"actor_id"`
	RelationKind   RelationKind       `json:"relation_kind,omitempty"`
	Before         taskTraceUndoState `json:"before"`
	After          taskTraceUndoState `json:"after"`
	Fields         []string           `json:"fields,omitempty"`
	Parts          []string           `json:"changed_parts,omitempty"`
	Guards         []string           `json:"guards,omitempty"`
	ViewIDs        []int64            `json:"view_ids,omitempty"`
	Barrier        string             `json:"barrier,omitempty"`
}

func (snap *taskTraceUndoCapture) scopeTaskIDs() []int64 {
	ids := []int64{snap.TaskID}
	seen := map[int64]bool{snap.TaskID: true}
	for _, id := range snap.SubtreeTaskIDs {
		if id > 0 && !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	return ids
}

func taskTraceUndoBean(kind string) any {
	switch kind {
	case "positions":
		return &TaskPosition{}
	case "buckets":
		return &TaskBucket{}
	case "reminders":
		return &TaskReminder{}
	case "assignees":
		return &TaskAssginee{}
	case "favorites":
		return &Favorite{}
	case "relations":
		return &TaskRelation{}
	case "comments", "legacy":
		return &TaskComment{}
	case "attachments":
		return &TaskAttachment{}
	case "labels":
		return &LabelTask{}
	case "time_entries":
		return &TimeEntry{}
	case "reactions":
		return &Reaction{}
	}
	return nil
}
func taskTraceUndoRowOf(s *xorm.Session, bean any) (taskTraceUndoRow, error) {
	table, err := s.Engine().TableInfo(bean)
	if err != nil {
		return nil, err
	}
	value := reflect.Indirect(reflect.ValueOf(bean))
	row := taskTraceUndoRow{}
	for _, col := range table.Columns() {
		if col.IsUpdated {
			continue
		}
		field := value.FieldByIndex(col.FieldIndex)
		v := field.Interface()
		if tm, ok := v.(time.Time); ok {
			v = tm.UTC()
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		row[col.FieldName] = raw
	}
	return row, nil
}
func taskTraceUndoSetBean(row taskTraceUndoRow, bean any) error {
	value := reflect.Indirect(reflect.ValueOf(bean))
	for key, raw := range row {
		field := value.FieldByName(key)
		if !field.IsValid() || !field.CanAddr() {
			return fmt.Errorf("unknown undo field %q", key)
		}
		if err := json.Unmarshal(raw, field.Addr().Interface()); err != nil {
			return err
		}
	}
	return nil
}
func taskTraceUndoReadRows(s *xorm.Session, bean any, cond builder.Cond) ([]taskTraceUndoRow, error) {
	rows := []taskTraceUndoRow{}
	typ := reflect.TypeOf(bean).Elem()
	list := reflect.New(reflect.SliceOf(typ))
	if err := lockingSession(s).Where(cond).Find(list.Interface()); err != nil {
		return nil, err
	}
	value := list.Elem()
	for i := 0; i < value.Len(); i++ {
		row, err := taskTraceUndoRowOf(s, value.Index(i).Addr().Interface())
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	taskTraceUndoSortRows(rows)
	return rows, nil
}
func taskTraceUndoSortRows(rows []taskTraceUndoRow) {
	sort.Slice(rows, func(i, j int) bool {
		a, _ := json.Marshal(rows[i])
		b, _ := json.Marshal(rows[j])
		return bytes.Compare(a, b) < 0
	})
}
func taskTraceUndoInt(row taskTraceUndoRow, key string) int64 {
	var value int64
	_ = json.Unmarshal(row[key], &value)
	return value
}
func taskTraceUndoString(row taskTraceUndoRow, key string) string {
	var value string
	_ = json.Unmarshal(row[key], &value)
	return value
}
func taskTraceUndoSemantic(kind string, rows []taskTraceUndoRow) string {
	normalized := make([]taskTraceUndoRow, 0, len(rows))
	for _, row := range rows {
		copyRow := taskTraceUndoRow{}
		for key, value := range row {
			if key == "Updated" {
				continue
			}
			if (kind == "reminders" || kind == "assignees" || kind == "relations") && (key == "ID" || key == "Created") {
				continue
			}
			copyRow[key] = value
		}
		normalized = append(normalized, copyRow)
	}
	taskTraceUndoSortRows(normalized)
	raw, _ := json.Marshal(normalized)
	return string(raw)
}
func taskTraceUndoSame(kind string, a, b []taskTraceUndoRow) bool {
	return taskTraceUndoSemantic(kind, a) == taskTraceUndoSemantic(kind, b)
}
func taskTraceUndoPart(state *taskTraceUndoState, name string, rows []taskTraceUndoRow, err error) error {
	if err != nil {
		return err
	}
	state.Parts[name] = rows
	return nil
}
func taskTraceUndoReadTask(s *xorm.Session, id int64) (taskTraceUndoRow, error) {
	if id == 0 {
		return nil, nil
	}
	task := &Task{}
	has, err := lockingSession(s).Unscoped().ID(id).Get(task)
	if err != nil || !has {
		return nil, err
	}
	return taskTraceUndoRowOf(s, task)
}

func captureTaskTraceUndo(s *xorm.Session, a web.Auth, method string, model any) (any, bool, error) {
	snap := &taskTraceUndoCapture{Version: 1, Method: method, ActorID: a.GetID()}
	switch object := model.(type) {
	case *TaskTracePersonalPriority:
		if method != "update" {
			return nil, false, nil
		}
		snap.Kind = "priority"
		snap.TaskID = object.TaskID
		snap.OutstandingID = object.OutstandingID
	case *Task:
		if method == "create" && object.creationRequest != nil && object.creationRequest.TaskID != 0 {
			return nil, false, nil
		}
		if method != "create" && method != "update" && method != "delete" {
			return nil, false, nil
		}
		snap.Kind = "task"
		snap.TaskID = object.ID
		snap.ProjectID = object.ProjectID
		if method == "create" {
			snap.TaskID = 0
		} else {
			row, err := taskTraceUndoReadTask(s, snap.TaskID)
			if err != nil {
				return nil, true, err
			}
			snap.ProjectID = taskTraceUndoInt(row, "ProjectID")
			if method == "delete" && object.localViewDeletion {
				snap.Kind = "hide"
				snap.SubtreeTaskIDs = object.deletionScopeIDs
			} else if method == "delete" && taskTraceTeamEnabled() {
				tasks, scopeErr := taskTraceTaskDeletionScope(s, object.ID)
				if scopeErr != nil {
					return nil, true, scopeErr
				}
				if len(tasks) > 1 {
					for _, task := range tasks {
						snap.SubtreeTaskIDs = append(snap.SubtreeTaskIDs, task.ID)
					}
				}
			}
		}
	case *TaskComment:
		if method != "create" && method != "update" && method != "delete" {
			return nil, false, nil
		}
		snap.Kind = "comment"
		snap.TaskID = object.TaskID
		snap.CommentID = object.ID
		if method == "create" {
			snap.CommentID = 0
		} else {
			old := &TaskComment{ID: object.ID}
			if err := getTaskCommentSimple(s, old); err != nil {
				return nil, true, err
			}
			snap.TaskID = old.TaskID
		}
	case *TaskTraceMove:
		if method != "create" {
			return nil, false, nil
		}
		snap.Kind = "move"
		snap.TaskID = object.TaskID
		snap.ViewID = object.ProjectViewID
		snap.ProjectID = object.task.ProjectID
		if object.ProjectID != object.task.ProjectID {
			// Match the existing cross-project Task.Update barrier: restoring only
			// relations and positions would leave the subtree in the wrong project.
			snap.Barrier = "跨项目移动暂不支持撤销，请在概览中将任务拖回原项目。" //nolint:gosmopolitan // TaskTrace displays localized operation messages in its Chinese UI.
		}
	case *TaskTraceOutstandingMove:
		if method != "create" {
			return nil, false, nil
		}
		snap.Kind = "outstanding"
		snap.OutstandingID = object.ItemID
		snap.TaskID = object.TaskID
		snap.OtherTaskID = object.TargetTaskID
	case *TaskRelation:
		if method != "create" && method != "delete" {
			return nil, false, nil
		}
		snap.Kind = "relation"
		snap.TaskID = object.TaskID
		snap.OtherTaskID = object.OtherTaskID
		snap.RelationKind = object.RelationKind
	case *TaskPosition:
		if method != "update" {
			return nil, false, nil
		}
		snap.Kind = "position"
		snap.TaskID = object.TaskID
		snap.ViewID = object.ProjectViewID
	default:
		return nil, false, nil
	}
	if err := snap.lockScope(s); err != nil {
		return nil, true, err
	}
	before, err := snap.readState(s)
	if err != nil {
		return nil, true, err
	}
	snap.Before = before
	return snap, true, nil
}
func (snap *taskTraceUndoCapture) readState(s *xorm.Session) (taskTraceUndoState, error) {
	state := taskTraceUndoState{Parts: map[string][]taskTraceUndoRow{}}
	if snap.Kind == "priority" {
		priority, err := taskTracePersonalPriorityValue(s, snap.TaskID, snap.OutstandingID)
		if err != nil {
			return state, err
		}
		raw, err := json.Marshal(priority)
		state.Task = taskTraceUndoRow{"Priority": raw}
		return state, err
	}
	put := func(name string, cond builder.Cond) error {
		rows, err := taskTraceUndoReadRows(s, taskTraceUndoBean(name), cond)
		return taskTraceUndoPart(&state, name, rows, err)
	}
	switch snap.Kind {
	case "hide":
		row, err := taskTraceUndoReadTask(s, snap.TaskID)
		state.Task = taskTraceUndoRow{"TaskTraceHiddenBy": row["TaskTraceHiddenBy"]}
		return state, err
	case "task":
		var err error
		state.Task, err = taskTraceUndoReadTask(s, snap.TaskID)
		if err != nil {
			return state, err
		}
		taskIDs := []int64{snap.TaskID}
		if len(snap.SubtreeTaskIDs) > 0 {
			taskIDs = snap.SubtreeTaskIDs
			rows := []taskTraceUndoRow{}
			for _, id := range taskIDs {
				if id == snap.TaskID {
					continue
				}
				row, readErr := taskTraceUndoReadTask(s, id)
				if readErr != nil {
					return state, readErr
				}
				if row == nil {
					return state, taskTraceUndoConflict()
				}
				rows = append(rows, row)
			}
			taskTraceUndoSortRows(rows)
			state.Parts["subtree_tasks"] = rows
		}
		// Only this project can be renumbered by task writes. Existing positions of
		// this task in saved-filter views are included for delete/restore as well.
		if err = put("positions", builder.Or(builder.In("project_view_id", builder.Select("id").From("project_views").Where(builder.Eq{"project_id": snap.ProjectID})), builder.In("task_id", taskIDs))); err != nil {
			return state, err
		}
		for _, name := range []string{"buckets", "reminders", "assignees"} {
			if err = put(name, builder.In("task_id", taskIDs)); err != nil {
				return state, err
			}
		}
		if err = put("favorites", builder.And(builder.In("entity_id", taskIDs), builder.Eq{"user_id": snap.ActorID, "kind": FavoriteKindTask})); err != nil {
			return state, err
		}
		if snap.Method != "update" {
			for _, name := range []string{"comments", "attachments", "labels", "time_entries"} {
				if err = put(name, builder.In("task_id", taskIDs)); err != nil {
					return state, err
				}
			}
			if err = put("relations", builder.Or(builder.In("task_id", taskIDs), builder.In("other_task_id", taskIDs))); err != nil {
				return state, err
			}
			if err = put("reactions", builder.And(builder.In("entity_id", taskIDs), builder.Eq{"entity_kind": ReactionKindTask})); err != nil {
				return state, err
			}
		}
	case "comment":
		if err := put("comments", builder.Eq{"id": snap.CommentID}); err != nil {
			return state, err
		}
		if err := put("reactions", builder.Eq{"entity_id": snap.CommentID, "entity_kind": ReactionKindComment}); err != nil {
			return state, err
		}
	case "outstanding":
		comments := []taskTraceUndoRow{}
		legacy := []taskTraceUndoRow{}
		for index, id := range []int64{snap.TaskID, snap.OtherTaskID} {
			if index == 1 && snap.TaskID == id {
				continue
			}
			var history []*TaskComment
			if err := lockingSession(s).Where("task_id = ?", id).Find(&history); err != nil {
				return state, err
			}
			shared, err := taskTraceParseOutstanding(history)
			if err != nil {
				return state, err
			}
			if shared.comment != nil {
				row, err := taskTraceUndoRowOf(s, shared.comment)
				if err != nil {
					return state, err
				}
				comments = append(comments, row)
			}
			for _, note := range history {
				if strings.Contains(note.Comment, taskTraceOutstandingHeading) {
					continue
				}
				row, err := taskTraceUndoRowOf(s, note)
				if err != nil {
					return state, err
				}
				if snap.OutstandingID != "" && taskTraceActivityItem(note.Comment) == snap.OutstandingID {
					comments = append(comments, row)
					continue
				}
				legacy = append(legacy, row)
			}
		}
		taskTraceUndoSortRows(comments)
		taskTraceUndoSortRows(legacy)
		state.Parts["comments"] = comments
		state.Parts["legacy"] = legacy
	case "move":
		if err := put("relations", builder.Or(builder.Eq{"task_id": snap.TaskID, "relation_kind": RelationKindParenttask}, builder.Eq{"other_task_id": snap.TaskID, "relation_kind": RelationKindSubtask})); err != nil {
			return state, err
		}
		if err := put("positions", builder.Eq{"project_view_id": snap.ViewID}); err != nil {
			return state, err
		}
	case "position":
		if err := put("positions", builder.Eq{"project_view_id": snap.ViewID}); err != nil {
			return state, err
		}
	case "relation":
		if err := put("relations", builder.Or(builder.Eq{"task_id": snap.TaskID, "other_task_id": snap.OtherTaskID, "relation_kind": snap.RelationKind}, builder.Eq{"task_id": snap.OtherTaskID, "other_task_id": snap.TaskID, "relation_kind": getInverseRelation(snap.RelationKind)})); err != nil {
			return state, err
		}
	}
	return state, nil
}

func finishTaskTraceUndo(s *xorm.Session, a web.Auth, method string, model any, before any) (string, string, []int64, bool, error) {
	snap, ok := before.(*taskTraceUndoCapture)
	if !ok || snap == nil {
		return "", "", nil, false, nil
	}
	switch object := model.(type) {
	case *TaskTraceOutstandingMove:
		snap.MoveScope = object.moveScope
		snap.MoveFileIDs = object.createdFiles
	case *Task:
		if method == "create" {
			snap.TaskID = object.ID
		}
	case *TaskComment:
		if method == "create" {
			if object.creationReplayed {
				return "", "", nil, false, nil
			}
			snap.CommentID = object.ID
		}
	}
	after, err := snap.readState(s)
	if err != nil {
		return "", "", nil, false, err
	}
	snap.After = after
	if snap.Kind == "priority" && !bytes.Equal(snap.Before.Task["Priority"], snap.After.Task["Priority"]) {
		snap.Fields = []string{"Priority"}
	}
	if snap.Kind == "task" && snap.Method == "update" {
		for field, old := range snap.Before.Task {
			if !bytes.Equal(old, snap.After.Task[field]) {
				snap.Fields = append(snap.Fields, field)
			}
		}
		sort.Strings(snap.Fields)
		for _, field := range snap.Fields {
			if field == "ProjectID" || field == "Index" || field == "UID" || field == "CreatedByID" || field == "DeletedAt" {
				snap.Barrier = "跨项目移动等任务结构操作暂不支持撤销，请在当前操作中手动恢复。"
			}
		}
	}
	if snap.Kind == "task" && snap.Method != "update" {
		snap.Guards = []string{"comments", "attachments", "labels", "relations", "time_entries", "reactions", "reminders", "assignees", "favorites"}
		if len(snap.SubtreeTaskIDs) > 0 {
			snap.Guards = append(snap.Guards, "subtree_tasks")
		}
	}
	if snap.Kind == "comment" && snap.Method != "update" {
		snap.Guards = []string{"reactions"}
	}
	if snap.Kind == "outstanding" && len(snap.Before.Parts["comments"]) < len(snap.After.Parts["comments"]) {
		snap.Guards = []string{"legacy"}
	}
	isGuard := func(name string) bool {
		for _, guard := range snap.Guards {
			if guard == name {
				return true
			}
		}
		return false
	}
	for name, rows := range snap.After.Parts {
		if name == "legacy" || isGuard(name) {
			continue
		}
		if !taskTraceUndoSame(name, snap.Before.Parts[name], rows) {
			snap.Parts = append(snap.Parts, name)
		}
	}
	sort.Strings(snap.Parts)
	if slices.Contains(snap.Parts, "positions") {
		snap.limitPositions(nil)
	}
	changed := len(snap.Parts) > 0 || len(snap.Fields) > 0
	if snap.Kind == "hide" {
		changed = !bytes.Equal(snap.Before.Task["TaskTraceHiddenBy"], snap.After.Task["TaskTraceHiddenBy"])
	}
	if snap.Kind == "task" && snap.Method != "update" {
		changed = !taskTraceUndoSame("task", []taskTraceUndoRow{snap.Before.Task}, []taskTraceUndoRow{snap.After.Task})
	}
	if !changed {
		return "", "", nil, false, nil
	}
	ids := snap.scopeTaskIDs()
	if snap.OtherTaskID != 0 && snap.OtherTaskID != snap.TaskID {
		ids = append(ids, snap.OtherTaskID)
	}
	//nolint:gosmopolitan // These action labels are displayed directly in the Chinese TaskTrace UI.
	labels := map[string]string{"hide": "移除本机共享任务视图", "priority": "修改个人优先级", "task": "修改任务", "comment": "修改进展或遗留事项", "move": "移动任务", "position": "调整任务顺序", "relation": "调整任务层级", "outstanding": "移动遗留事项"}
	label := labels[snap.Kind]
	if snap.Kind == "task" && method == "create" {
		label = "新增任务"
	}
	if snap.Kind == "task" && method == "delete" {
		label = "删除任务"
	}
	// Keep only relevant fields and parts on disk. Large attachment metadata and
	// ordinary comment bodies are retained only when guarding task life cycles.
	if snap.Kind == "task" && method == "update" {
		old, newRow := taskTraceUndoRow{}, taskTraceUndoRow{}
		for _, field := range snap.Fields {
			old[field] = snap.Before.Task[field]
			newRow[field] = snap.After.Task[field]
		}
		snap.Before.Task, snap.After.Task = old, newRow
	}
	keep := map[string]bool{}
	for _, name := range append(snap.Parts, snap.Guards...) {
		keep[name] = true
	}
	for name := range snap.Before.Parts {
		if !keep[name] {
			delete(snap.Before.Parts, name)
		}
	}
	for name := range snap.After.Parts {
		if !keep[name] {
			delete(snap.After.Parts, name)
		}
	}
	raw, err := json.Marshal(snap)
	return string(raw), label, ids, true, err
}

// Snapshots from older builds contain all positions in a changed view. Use
// the same task/view keys for comparison and restore, including when an
// unrelated task arrived after the original operation.
func (snap *taskTraceUndoCapture) limitPositions(current *taskTraceUndoState) {
	const kind = "positions"
	changes := make(map[string]taskTraceUndoRow)
	for _, row := range snap.Before.Parts[kind] {
		changes[taskTraceUndoRowKey(kind, row)] = row
	}
	for _, row := range snap.After.Parts[kind] {
		key := taskTraceUndoRowKey(kind, row)
		if old, exists := changes[key]; exists && bytes.Equal(old["Position"], row["Position"]) {
			delete(changes, key)
			continue
		}
		changes[key] = row
	}
	for _, state := range []*taskTraceUndoState{&snap.Before, &snap.After, current} {
		if state != nil {
			state.Parts[kind] = slices.DeleteFunc(state.Parts[kind], func(row taskTraceUndoRow) bool {
				_, changed := changes[taskTraceUndoRowKey(kind, row)]
				return !changed
			})
		}
	}
	if current == nil && snap.Kind == "task" {
		// Older builds still use view_ids to check task undo entries.
		views := map[int64]bool{}
		for _, row := range changes {
			views[taskTraceUndoInt(row, "ProjectViewID")] = true
		}
		for id := range views {
			snap.ViewIDs = append(snap.ViewIDs, id)
		}
		slices.Sort(snap.ViewIDs)
	}
}

func taskTraceUndoRowKey(kind string, row taskTraceUndoRow) string {
	switch kind {
	case "positions", "buckets":
		return fmt.Sprintf("%d/%d", taskTraceUndoInt(row, "TaskID"), taskTraceUndoInt(row, "ProjectViewID"))
	case "favorites":
		return fmt.Sprintf("%d/%d/%d", taskTraceUndoInt(row, "EntityID"), taskTraceUndoInt(row, "UserID"), taskTraceUndoInt(row, "Kind"))
	default:
		return fmt.Sprint(taskTraceUndoInt(row, "ID"))
	}
}

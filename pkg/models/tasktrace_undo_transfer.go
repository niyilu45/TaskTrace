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
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"code.vikunja.io/api/pkg/web"
	"xorm.io/xorm"
)

type taskTraceMoveLists struct {
	source, target       taskTraceUndoList
	sourceRow, targetRow taskTraceUndoRow
	activity             map[int64]taskTraceUndoRow
}

func (snap *taskTraceUndoCapture) moveLists(state taskTraceUndoState) (taskTraceMoveLists, bool) {
	var lists taskTraceMoveLists
	lists.activity = make(map[int64]taskTraceUndoRow)
	for _, row := range state.Parts["comments"] {
		body := taskTraceUndoString(row, "Comment")
		if taskTraceActivityItem(body) == snap.OutstandingID {
			lists.activity[taskTraceUndoInt(row, "ID")] = row
			continue
		}
		list, ok := taskTraceUndoListOf(body)
		if !ok {
			return lists, false
		}
		switch taskTraceUndoInt(row, "TaskID") {
		case snap.TaskID:
			lists.sourceRow, lists.source = row, list
		case snap.OtherTaskID:
			lists.targetRow, lists.target = row, list
		default:
			return lists, false
		}
	}
	return lists, true
}

func taskTraceUndoListRow(row taskTraceUndoRow, list taskTraceUndoList) (taskTraceUndoRow, error) {
	desired := maps.Clone(row)
	body, err := json.Marshal(list.render())
	if err != nil {
		return nil, err
	}
	desired["Comment"] = body
	return desired, nil
}

func (m *TaskTraceOutstandingMove) restoreMovedContent(s *xorm.Session, a web.Auth, original, saved, actual string) (string, error) {
	canonical := func(value string) string {
		return taskTraceTeamCanonicalFieldValue(TaskTraceTeamTask{}, "outstanding:"+m.ItemID, value)
	}
	if canonical(actual) == canonical(saved) {
		return original, nil
	}
	// An earlier confirmation cannot authorize exporting later private edits.
	if len(m.shares) == 0 {
		return "", taskTraceUndoConflict()
	}
	if !strings.Contains(actual, "/attachments/") {
		return actual, nil
	}
	return m.copyImages(s, a, actual)
}

// Restore a transfer by reversing just its two list edits. Keep later edits
// with the item and remap their attachments back to the original task.
func (snap *taskTraceUndoCapture) restoreTransfer(s *xorm.Session, a web.Auth, current taskTraceUndoState, reverse *TaskTraceOutstandingMove) error {
	before, beforeOK := snap.moveLists(snap.Before)
	after, afterOK := snap.moveLists(snap.After)
	live, liveOK := snap.moveLists(current)
	if !beforeOK || !afterOK || !liveOK || before.sourceRow == nil || after.sourceRow == nil || after.targetRow == nil {
		// Older lists migrated from daily reports require exact validation.
		return nil
	}
	id := snap.OutstandingID
	original, wasInSource := before.source.items[id]
	saved, wasMoved := after.target.items[id]
	actual, present := live.target.items[id]
	_, exists := live.source.items[id]
	if !wasInSource || !wasMoved || !present || exists || taskTraceUndoInt(after.targetRow, "ID") != taskTraceUndoInt(live.targetRow, "ID") {
		return taskTraceUndoConflict()
	}
	if before.targetRow == nil && len(after.target.items) > 1 {
		return nil
	}
	if live.sourceRow == nil {
		if err := snap.checkLegacyTransfer(current, snap.TaskID); err != nil {
			return err
		}
		if len(after.source.items) > 0 {
			return taskTraceUndoConflict()
		}
		live.sourceRow = before.sourceRow
		live.source, _ = taskTraceUndoListOf("")
	}
	if before.targetRow == nil && len(live.target.items) == 1 {
		if err := snap.checkLegacyTransfer(current, snap.OtherTaskID); err != nil {
			return err
		}
	}
	original, err := reverse.restoreMovedContent(s, a, original, saved, actual)
	if err != nil {
		return err
	}
	if priority := live.target.priorities[id]; priority != "" {
		before.source.priorities[id] = priority
	}
	before.source.items[id] = original
	if _, err := live.source.reverse(before.source, after.source); err != nil {
		return err
	}
	delete(live.target.items, id)
	rows, err := live.restoredRows(before, after)
	if err != nil {
		return err
	}
	snap.Before.Parts["comments"] = rows
	snap.After.Parts["comments"] = current.Parts["comments"]
	snap.Before.Parts["legacy"] = nil
	snap.Guards = slices.DeleteFunc(snap.Guards, func(key string) bool { return key == "legacy" })
	return nil
}

func (live taskTraceMoveLists) restoredRows(before, after taskTraceMoveLists) ([]taskTraceUndoRow, error) {
	source, err := taskTraceUndoListRow(live.sourceRow, live.source)
	if err != nil {
		return nil, err
	}
	rows := []taskTraceUndoRow{source}
	if len(live.target.items) > 0 || before.targetRow != nil {
		target, err := taskTraceUndoListRow(live.targetRow, live.target)
		if err != nil {
			return nil, err
		}
		rows = append(rows, target)
	}
	// Remove only the actions created by this drag. Never restore deleted
	// history or replace a later comment written by a different participant.
	for key, row := range live.activity {
		if old := after.activity[key]; old != nil && before.activity[key] == nil {
			if !taskTraceUndoSame("comments", []taskTraceUndoRow{row}, []taskTraceUndoRow{old}) {
				return nil, taskTraceUndoConflict()
			}
			continue
		}
		rows = append(rows, row)
	}
	taskTraceUndoSortRows(rows)
	return rows, nil
}

// Ignore ordinary comments and daily updates when restoring standalone
// checklists. If a checklist disappears or reappears, however, it replaces
// the legacy list embedded in the latest daily entry. Check that list only.
func taskTraceUndoLegacyItems(state taskTraceUndoState, task int64) ([]taskTraceOutstandingItem, error) {
	var comments []*TaskComment
	for _, row := range state.Parts["legacy"] {
		if taskTraceUndoInt(row, "TaskID") != task {
			continue
		}
		var comment TaskComment
		if err := taskTraceUndoSetBean(row, &comment); err != nil {
			return nil, err
		}
		comments = append(comments, &comment)
	}
	list, err := taskTraceParseOutstanding(comments)
	if err != nil {
		return nil, err
	}
	return list.items, nil
}

func (snap *taskTraceUndoCapture) checkLegacyTransfer(current taskTraceUndoState, task int64) error {
	saved, err := taskTraceUndoLegacyItems(snap.After, task)
	if err != nil {
		return err
	}
	live, err := taskTraceUndoLegacyItems(current, task)
	if err != nil {
		return err
	}
	if !slices.Equal(saved, live) {
		return taskTraceUndoConflict()
	}
	return nil
}

func (snap *taskTraceUndoCapture) finishTransfer(s *xorm.Session, reverse *TaskTraceOutstandingMove, group []*TaskTraceUndo) error {
	if reverse.TaskID == reverse.TargetTaskID {
		return snap.queueOrderUndo(s)
	}
	if err := taskTraceQueueItemRemovals(s, reverse.TaskID, []string{reverse.ItemID}); err != nil {
		return err
	}
	if len(group) > 0 {
		for _, fileID := range snap.MoveFileIDs {
			group[0].detached[fileID] = snap.OtherTaskID
		}
	}
	// Later edits leave activity snapshots at the intermediate task even
	// after the item returns. Keep this stop in the route so its history and
	// images receive the original item's visibility rules before publication.
	for _, row := range snap.Before.Parts["comments"] {
		if taskTraceUndoInt(row, "TaskID") == reverse.TaskID && taskTraceActivityItem(taskTraceUndoString(row, "Comment")) == reverse.ItemID {
			return reverse.queueSharedMove(s)
		}
	}
	return reverse.queueReverseMove(s)
}

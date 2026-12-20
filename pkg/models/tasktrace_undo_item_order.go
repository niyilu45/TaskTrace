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
)

// Restore only the dragged row. A separate reorder, later note edit or new
// activity must not be undone by restoring the entire checklist comment.
func (snap *taskTraceUndoCapture) restoreItemOrder(current taskTraceUndoState) error {
	const key = "comments"
	checklist := func(state taskTraceUndoState) (taskTraceUndoList, int) {
		for index, row := range state.Parts[key] {
			body := taskTraceUndoString(row, "Comment")
			if taskTraceTeamIsOutstanding(body) {
				if list, ok := taskTraceUndoListOf(body); ok {
					return list, index
				}
			}
		}
		return taskTraceUndoList{}, -1
	}
	original, start := checklist(snap.Before)
	saved, finish := checklist(snap.After)
	live, at := checklist(current)
	if start < 0 || finish < 0 || at < 0 {
		return taskTraceUndoConflict()
	}
	row := current.Parts[key][at]
	rowID := taskTraceUndoInt(row, "ID")
	if rowID != taskTraceUndoInt(snap.Before.Parts[key][start], "ID") || rowID != taskTraceUndoInt(snap.After.Parts[key][finish], "ID") {
		return taskTraceUndoConflict()
	}
	if err := live.undoReorder(snap.OutstandingID, original, saved); err != nil {
		return err
	}
	body, err := json.Marshal(live.render())
	if err != nil {
		return err
	}
	snap.After.Parts[key] = current.Parts[key]
	snap.Before.Parts[key] = slices.Clone(current.Parts[key])
	snap.Before.Parts[key][at] = maps.Clone(row)
	snap.Before.Parts[key][at]["Comment"] = body
	return nil
}

// A row outside the drag may have moved from one side of the interval
// to the other. Undo is still local if the entire crossed block and both
// of its immediate boundaries (including list edges) remain intact.
func taskTraceIntactOrderInterval(saved, live []string, last, to, from int) bool {
	first, end := min(last, to), max(last, to)+1
	start := max(0, first-1)
	stop := min(len(saved), end+1)
	offset := from - last
	if start+offset < 0 || stop+offset > len(live) {
		return false
	}
	if (first == 0 && offset != 0) || (end == len(saved) && stop+offset != len(live)) {
		return false
	}
	return slices.Equal(saved[start:stop], live[start+offset:stop+offset])
}

func (list *taskTraceUndoList) undoReorder(id string, original, saved taskTraceUndoList) error {
	from := slices.Index(list.order, id)
	to := slices.Index(original.order, id)
	last := slices.Index(saved.order, id)
	if from < 0 || to < 0 || last < 0 || last == to || len(saved.order) != len(original.order) {
		return taskTraceUndoConflict()
	}
	// A later drag across a surviving neighbor may have superseded this one.
	// Never infer a new location for an item that has already moved again.
	positions := make(map[string]int, len(list.order))
	for i, key := range list.order {
		positions[key] = i
	}
	for i, key := range saved.order {
		if pos, ok := positions[key]; ok && (pos < from) != (i < last) {
			if !taskTraceIntactOrderInterval(saved.order, list.order, last, to, from) {
				return taskTraceUndoConflict()
			}
			break
		}
	}
	// Undo only the interval crossed by this drag. Anchoring to an unrelated
	// row just outside the interval would also undo part of a neighbor's move.
	target := -1
	if last < to {
		for _, key := range original.order[last:to] {
			if pos, ok := positions[key]; ok {
				target = max(target, pos+1)
			}
		}
	} else {
		for _, key := range original.order[to+1 : last+1] {
			if pos, ok := positions[key]; ok && (target < 0 || pos < target) {
				target = pos
			}
		}
	}
	if target < 0 {
		return taskTraceUndoConflict()
	}
	if target > from {
		target--
	}
	if target == from {
		return taskTraceUndoConflict()
	}
	list.order = slices.Delete(list.order, from, from+1)
	list.order = slices.Insert(list.order, target, id)
	return nil
}

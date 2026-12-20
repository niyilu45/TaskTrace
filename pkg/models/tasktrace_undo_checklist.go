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

	"golang.org/x/net/html"
	"xorm.io/xorm"
)

// Undo operates on one database. Give each local image reference a stable,
// reversible name for the shared merge planner. Validate the restored paths
// and attachment access after merging, just as for unmodified snapshots.
type taskTraceUndoTextPlanner func(string, []taskTraceParagraphEdit) (taskTraceParagraphPlan, bool)

func taskTraceUndoText(before, after, live string, planner taskTraceUndoTextPlanner) (string, bool) {
	references := map[string]string{}
	for _, body := range []string{before, after, live} {
		if strings.Contains(body, "tasktrace-team-attachment:") {
			return "", false
		}
		for _, path := range taskTraceTeamAttachmentReference.FindAllString(body, -1) {
			references[path] = "tasktrace-team-attachment:" + taskTraceTeamVersion(path)
		}
	}
	plan, ok := planner(taskTraceTeamReplaceAttachments(live, references), []taskTraceParagraphEdit{{
		before: taskTraceTeamReplaceAttachments(after, references),
		after:  taskTraceTeamReplaceAttachments(before, references),
	}})
	if !ok || plan.disputed {
		return "", false
	}
	paths := make(map[string]string, len(references))
	for path, ref := range references {
		paths[ref] = path
	}
	merged := taskTraceTeamReplaceAttachments(plan.base, paths)
	return merged, merged != live && !strings.Contains(merged, "tasktrace-team-attachment:")
}

type taskTraceUndoList struct {
	items      map[string]string
	order      []string
	priorities map[string]string
}

// Only a single direct note can safely contain list bullets. The field
// merger would flatten multiple notes or mistake an unmarked sublist for a title.
func taskTraceUndoStableRow(row *html.Node) bool {
	if strings.TrimSpace(taskTraceAttribute(row, "data-id")) == "" {
		return false
	}
	const marker = "data-tasktrace-outstanding-note"
	hasNote := false
	for child := range row.ChildNodes() {
		note := taskTraceOutstandingNoteNode(child) || taskTraceAttribute(child, marker) == "true"
		if note {
			if hasNote || child.Data != "aside" {
				return false
			}
			hasNote = true
		}
		for n := range child.Descendants() {
			if n.Type == html.ElementNode && ((!note && n.Data == "li") || taskTraceOutstandingNoteNode(n) || taskTraceAttribute(n, marker) == "true") {
				return false
			}
		}
	}
	return true
}

func taskTraceUndoListOf(body string) (taskTraceUndoList, bool) {
	if body == "" {
		return taskTraceUndoList{
			items:      map[string]string{},
			priorities: map[string]string{},
		}, true
	}
	// Only rebase a standalone checklist with unique, stable item IDs. A
	// legacy daily report can also contain list items and must stay intact.
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return taskTraceUndoList{}, false
	}
	heading := taskTraceFirstHeading(doc)
	root := taskTraceOutstandingListNode(heading)
	if root == nil {
		return taskTraceUndoList{}, false
	}
	for _, row := range taskTraceOutstandingRows(root, false) {
		if !taskTraceUndoStableRow(row) {
			return taskTraceUndoList{}, false
		}
	}
	if taskTraceAttribute(heading, taskTraceOutstandingTypeAttribute) == taskTraceOutstandingType {
		if label := heading.FirstChild; label != nil && label.Type == html.TextNode && label.NextSibling == nil {
			label.Data = taskTraceOutstandingHeading
			body = taskTraceTeamRenderDocument(doc)
		}
	}
	list, err := taskTraceParseOutstandingRows([]*TaskComment{{
		ID:      1,
		Comment: body,
	}}, false)
	if err != nil || list.comment == nil || taskTraceValidateItemIDs(list.items) != nil ||
		taskTraceTeamCanonicalHTML(body, nil) != taskTraceTeamCanonicalHTML(list.render(), nil) {
		return taskTraceUndoList{}, false
	}
	items, order := taskTraceTeamOutstandingItems(body)
	if len(order) != len(list.items) {
		return taskTraceUndoList{}, false
	}
	return taskTraceUndoList{
		items:      items,
		order:      order,
		priorities: taskTraceTeamOutstandingPriorities(body),
	}, true
}

func (list *taskTraceUndoList) removedSince(other taskTraceUndoList) []string {
	var removed []string
	for _, id := range list.order {
		if _, exists := other.items[id]; !exists {
			removed = append(removed, id)
		}
	}
	return removed
}

func (list *taskTraceUndoList) render() string {
	if len(list.items) == 0 {
		return (&taskTraceOutstandingList{}).render()
	}
	return taskTraceTeamApplyOutstandingPriorities(taskTraceTeamOutstandingHTML(list.items, list.order), list.priorities)
}

// An empty original gallery has no paragraph to align the inverse against.
// Only subtract an intact run of unique pictures, preserving other additions
// and any later rename. A different wrapper is also a change to the picture.
func taskTraceUndoFirstGallery(shared string, changes []taskTraceParagraphEdit) (taskTraceParagraphPlan, bool) {
	if len(changes) != 1 {
		return taskTraceParagraphPlan{}, false
	}
	saved, ok := taskTraceTitleAndPictures(changes[0].before)
	if !ok || saved[0] != changes[0].after || saved[1] == "" {
		return taskTraceParagraphPlan{}, false
	}
	current, ok := taskTraceTitleAndPictures(shared)
	if !ok {
		return taskTraceParagraphPlan{}, false
	}
	prefix, suffix, found := strings.Cut(current[1], saved[1])
	if !found || strings.HasSuffix(prefix, "<p>") || strings.HasPrefix(suffix, "</p>") {
		return taskTraceParagraphPlan{}, false
	}
	return taskTraceParagraphPlan{base: current[0] + prefix + suffix}, true
}

func taskTraceUndoItemValue(before, after, live string) (string, bool) {
	parse := func(value string) teamItemParts {
		parts := parseTeamItemParts(value)
		if parts.fields[itemProgress] == "" {
			parts.fields[itemProgress] = "0"
		}
		return parts
	}
	old, saved, current := parse(before), parse(after), parse(live)
	for i, value := range old.fields {
		if value == saved.fields[i] && (i != itemCompletion || old.completedAt == saved.completedAt) {
			continue
		}
		if planner := taskTraceItemPlanner(i); planner != nil && current.fields[i] != saved.fields[i] {
			merged, ok := taskTraceUndoText(value, saved.fields[i], current.fields[i], planner)
			if !ok && (i == itemBody || (i == itemNote && value == "")) {
				merged, ok = taskTraceUndoText(value, saved.fields[i], current.fields[i], taskTraceUndoFirstGallery)
			}
			if !ok {
				return "", false
			}
			current.fields[i] = merged
			continue
		}
		if current.fields[i] != saved.fields[i] || (i == itemCompletion && current.completedAt != saved.completedAt) {
			return "", false
		}
		current.copyField(i, old)
	}
	return current.render(), true
}

// Reverse the original change against the live list, not the whole comment.
// Insert restored rows next to surviving neighbors without reordering new rows.
func (list *taskTraceUndoList) reverse(before, after taskTraceUndoList) (removed []string, err error) {
	retained := func(list, other taskTraceUndoList) []string {
		return slices.DeleteFunc(slices.Clone(list.order), func(id string) bool {
			_, kept := other.items[id]
			return !kept
		})
	}
	if !slices.Equal(retained(before, after), retained(after, before)) {
		return nil, taskTraceUndoConflict()
	}
	for _, id := range after.order {
		saved := after.items[id]
		old, existed := before.items[id]
		current, present := list.items[id]
		if !existed {
			canonical := func(value string) string {
				return taskTraceTeamCanonicalFieldValue(TaskTraceTeamTask{}, "outstanding:"+id, value)
			}
			if !present || canonical(current) != canonical(saved) {
				return nil, taskTraceUndoConflict()
			}
			removed = append(removed, id)
			delete(list.items, id)
			continue
		}
		if old != saved {
			value, ok := taskTraceUndoItemValue(old, saved, current)
			if !present || !ok {
				return nil, taskTraceUndoConflict()
			}
			list.items[id] = value
		}
		if before.priorities[id] != after.priorities[id] {
			if !present || list.priorities[id] != after.priorities[id] {
				return nil, taskTraceUndoConflict()
			}
			if priority := before.priorities[id]; priority != "" {
				list.priorities[id] = priority
			} else {
				delete(list.priorities, id)
			}
		}
	}
	// Group deleted rows by the next surviving original row, in linear time.
	insertions := map[string][]string{}
	next := ""
	for _, id := range slices.Backward(before.order) {
		_, present := list.items[id]
		if _, kept := after.items[id]; kept {
			if present {
				next = id
			}
			continue
		}
		if present {
			return nil, taskTraceUndoConflict()
		}
		list.items[id] = before.items[id]
		if priority := before.priorities[id]; priority != "" {
			list.priorities[id] = priority
		}
		insertions[next] = append(insertions[next], id)
	}
	order := make([]string, 0, len(list.items))
	for _, id := range append(list.order, "") {
		group := insertions[id]
		slices.Reverse(group)
		order = append(order, group...)
		if _, kept := list.items[id]; kept {
			order = append(order, id)
		}
	}
	list.order = order
	return removed, nil
}

func (snap *taskTraceUndoCapture) prepareChecklistUndo(s *xorm.Session) ([]string, error) {
	if snap.Kind != "comment" || !slices.Contains(snap.Parts, "comments") {
		return nil, nil
	}
	body := func(state taskTraceUndoState) string {
		if len(state.Parts["comments"]) == 1 {
			return taskTraceUndoString(state.Parts["comments"][0], "Comment")
		}
		return ""
	}
	initial, saved := body(snap.Before), body(snap.After)
	if !taskTraceTeamIsOutstanding(initial) && !taskTraceTeamIsOutstanding(saved) {
		return nil, nil
	}
	before, validBefore := taskTraceUndoListOf(initial)
	after, validAfter := taskTraceUndoListOf(saved)
	if !validBefore || !validAfter {
		return nil, nil
	}
	list, err := taskTraceReadOutstanding(lockingSession(s), snap.TaskID)
	if err != nil {
		return nil, err
	}
	if list.comment == nil {
		// Sync removes an empty list after its last row is deleted.
		if len(list.items) != 0 || len(after.items) != 0 || len(before.items) == 0 {
			return nil, taskTraceUndoConflict()
		}
		snap.Method = "delete"
		snap.After.Parts["comments"] = nil
		return nil, nil
	}
	if list.comment.ID != snap.CommentID && len(after.items) != 0 {
		return nil, taskTraceUndoConflict()
	}
	if list.comment.ID == snap.CommentID && saved == list.original {
		return after.removedSince(before), nil
	}
	live, ok := taskTraceUndoListOf(list.original)
	if !ok {
		return nil, taskTraceUndoConflict()
	}
	removed, err := live.reverse(before, after)
	if err != nil {
		return nil, err
	}
	actual, err := taskTraceUndoRowOf(s, list.comment)
	if err != nil {
		return nil, err
	}
	// The ordinary permission, route, image and version checks below must
	// authorize the exact inverse, including any item-only grants.
	if snap.Method == "delete" && taskTraceUndoInt(snap.Before.Parts["comments"][0], "AuthorID") != snap.ActorID {
		return nil, ErrGenericForbidden{}
	}
	snap.CommentID = list.comment.ID
	snap.After.Parts["comments"] = []taskTraceUndoRow{actual}
	if snap.Method == "create" && len(live.items) == 0 {
		return removed, nil
	}
	desired := maps.Clone(actual)
	desired["Comment"], err = json.Marshal(live.render())
	if err != nil {
		return nil, err
	}
	snap.Method = "update"
	snap.Before.Parts["comments"] = []taskTraceUndoRow{desired}
	return removed, nil
}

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
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"xorm.io/xorm"
)

// The local task and comment numbers in a quote are useful only on the PC
// that rendered it. Keep the original HTML for older readers and publish
// stable revision IDs separately, scoped to this task and quoted date.
type taskTraceReferenceTargets map[string][]string

// Two concurrent edits can carry the same quote with different local
// numbers. Compare the same generated header on each side and preserve the
// stable targets of every surviving quote, including one added by a writer
// other than the timestamp winner. Do not rewrite any snapshot content.
type taskTraceQuoteMerge struct {
	headers map[string]string
	targets taskTraceReferenceTargets
}

func (merge *taskTraceQuoteMerge) observe(row TaskTraceTeamComment) {
	if len(row.References) == 0 {
		return
	}
	for _, q := range taskTraceProgressQuotes(row.Body) {
		key := q.identity()
		ids, ok := row.References[key]
		if !ok {
			continue
		}
		if merge.headers == nil {
			merge.headers = map[string]string{}
			merge.targets = taskTraceReferenceTargets{}
		}
		if old, found := merge.targets[key]; !found || len(ids) > len(old) {
			merge.headers[key] = row.Body[q.start:q.end]
			merge.targets[key] = ids
		}
	}
}

func (merge *taskTraceQuoteMerge) comparable(body string) string {
	if len(merge.headers) == 0 {
		return body
	}
	var result strings.Builder
	cursor := 0
	for _, q := range taskTraceProgressQuotes(body) {
		if header, ok := merge.headers[q.identity()]; ok {
			result.WriteString(body[cursor:q.start])
			result.WriteString(header)
			cursor = q.end
		}
	}
	if cursor == 0 {
		return body
	}
	result.WriteString(body[cursor:])
	return result.String()
}

func (merge *taskTraceQuoteMerge) remaining(body string) taskTraceReferenceTargets {
	if len(merge.targets) == 0 {
		return nil
	}
	targets := taskTraceReferenceTargets{}
	for _, q := range taskTraceProgressQuotes(body) {
		if ids, ok := merge.targets[q.identity()]; ok {
			targets[q.identity()] = slices.Clone(ids)
		}
	}
	return targets
}

func (targets taskTraceReferenceTargets) mapped() bool {
	for _, ids := range targets {
		if len(ids) != 0 {
			return true
		}
	}
	return false
}

type taskTraceProgressQuote struct {
	start, end          int
	key, day, task, ids string
	missing             bool
}

var taskTraceQuoteID = regexp.MustCompile(`^r[0-9a-f]{32}$`)

// Only replace the application-generated header. Keep the snapshot, embedded
// images, references in user text and the original comment marker byte exact.
//
//nolint:gosmopolitan // Existing progress reference wire format.
var taskTraceQuoteHeading = regexp.MustCompile(`^\s*<p>\s*<strong>引用 ([0-9]{4}-[0-9]{2}-[0-9]{2}) 的进展</strong>\s*(?:<a href="/tasks/[0-9]+#comment-[0-9]+">查看原记录</a>|<span>原记录已不可用</span>)\s*</p>\s*<div data-tasktrace-reference-content="1">`)

func taskTraceProgressQuotes(body string) []taskTraceProgressQuote {
	if !strings.Contains(body, "data-tasktrace-reference=") {
		return nil
	}
	var quotes []taskTraceProgressQuote
	reader := html.NewTokenizer(strings.NewReader(body))
	depth, offset := 0, 0
	for {
		kind := reader.Next()
		if kind == html.ErrorToken {
			return quotes
		}
		start := offset
		offset += len(reader.Raw())
		if kind != html.StartTagToken && kind != html.EndTagToken {
			continue
		}
		token := reader.Token()
		if token.Data != "blockquote" {
			continue
		}
		if kind == html.EndTagToken {
			depth = max(0, depth-1)
			continue
		}
		depth++
		if depth != 1 {
			continue
		}
		tag := &html.Node{Attr: token.Attr}
		id := taskTraceAttribute(tag, "data-reference-id")
		if taskTraceAttribute(tag, "data-tasktrace-reference") != "1" || !taskTraceQuoteID.MatchString(id) {
			continue
		}
		heading := taskTraceQuoteHeading.FindStringSubmatch(body[offset:])
		if len(heading) != 2 || heading[1] != taskTraceAttribute(tag, "data-date") {
			continue
		}
		quotes = append(quotes, taskTraceProgressQuote{
			start: start, end: offset + len(heading[0]), key: id, day: heading[1],
			task: taskTraceAttribute(tag, "data-task-id"), ids: taskTraceAttribute(tag, "data-comment-ids"),
			missing: taskTraceAttribute(tag, "data-tasktrace-source-missing") == "1",
		})
	}
}

func (q taskTraceProgressQuote) identity() string { return q.key + "/" + q.day }

// Index each actual comment once. Never infer a source from a local row
// with a matching number on another task or from a different day.
func taskTraceExportReferences(taskID int64, comments []TaskTraceTeamComment, localIDs []int64) {
	var index map[int64]int
	for i := range comments {
		row := &comments[i]
		for _, q := range taskTraceProgressQuotes(row.Body) {
			if index == nil {
				index = make(map[int64]int, len(localIDs))
				for pos, id := range localIDs {
					index[id] = pos
				}
			}
			if row.References == nil {
				row.References = taskTraceReferenceTargets{}
			}
			ids := []string{}
			if !q.missing && q.task == strconv.FormatInt(taskID, 10) {
				for part := range strings.SplitSeq(q.ids, ",") {
					n, err := strconv.ParseInt(part, 10, 64)
					at, exists := index[n]
					if err != nil || n <= 0 || !exists || at == i {
						continue
					}
					if _, day := taskTraceProgressVersionHeading(comments[at].Body); day == q.day {
						ids = append(ids, comments[at].ID)
					}
				}
			}
			slices.Sort(ids)
			row.References[q.identity()] = slices.Compact(ids)
		}
	}
}

// The referenced row can disappear before another device downloads this
// quote. Keep its stable identity for a later explicit undo. A removed quote
// never leaves any targets behind.
func (row *TaskTraceTeamComment) keepReferenceTargets(previous TaskTraceTeamComment) bool {
	changed := false
	for key, current := range row.References {
		ids := previous.References[key]
		if len(ids) <= len(current) || slices.ContainsFunc(current, func(id string) bool {
			return !slices.Contains(ids, id)
		}) {
			continue
		}
		if !changed {
			// An event can still share its mapping with the original publication.
			row.References = maps.Clone(row.References)
			changed = true
		}
		row.References[key] = slices.Clone(ids)
	}
	return changed
}

// Saving a new daily revision while a quoted source is deleted copies a
// snapshot with no local link. Carry forward the stable targets only along
// explicit parent edges for the same author and day. A child can arrive
// before its parents, and only a strictly fuller mapping propagates again.
func taskTraceInheritReferenceTargets(events []TaskTraceTeamComment) {
	children := map[string][]int{}
	days := map[int]string{}
	var pending []int
	for i, event := range events {
		if event.Deleted || len(event.References) == 0 || taskTraceTeamMembershipName(event.Author) == "" {
			continue
		}
		heading, day := taskTraceProgressVersionHeading(event.Body)
		if day == "" {
			continue
		}
		days[i] = day
		for _, id := range taskTraceParentVersions(heading) {
			children[id] = append(children[id], i)
		}
		if event.References.mapped() {
			pending = append(pending, i)
		}
	}
	for len(pending) > 0 {
		i := pending[0]
		pending = pending[1:]
		parent := events[i]
		for _, j := range children[parent.ID] {
			child := &events[j]
			if days[i] == days[j] && taskTraceTeamMembersEqual(parent.Author, child.Author) && child.keepReferenceTargets(parent) {
				pending = append(pending, j)
			}
		}
	}
}

//nolint:gosmopolitan // These labels match the web and floating editors.
func (q taskTraceProgressQuote) header(task, ids, target string) string {
	flag := ""
	action := `<a href="/tasks/` + task + `#comment-` + target + `">查看原记录</a>`
	if target == "" {
		flag = ` data-tasktrace-source-missing="1"`
		action = `<span>原记录已不可用</span>`
	}
	return `<blockquote data-tasktrace-reference="1" data-reference-id="` + q.key + `" data-task-id="` + task + `" data-date="` + q.day + `" data-comment-ids="` + ids + `"` + flag + `><p><strong>引用 ` + q.day + ` 的进展</strong> ` + action + `</p><div data-tasktrace-reference-content="1">`
}

func (targets taskTraceReferenceTargets) localBody(body string, taskID int64, local map[string]*TaskComment) string {
	if len(targets) == 0 {
		return body
	}
	task := strconv.FormatInt(taskID, 10)
	var result strings.Builder
	cursor := 0
	for _, q := range taskTraceProgressQuotes(body) {
		keys, ok := targets[q.identity()]
		if !ok {
			continue
		}
		var ids []int64
		for _, key := range keys {
			source := local[key]
			if source == nil || source.TaskID != taskID || source.ID <= 0 {
				continue
			}
			if _, day := taskTraceProgressVersionHeading(source.Comment); day == q.day {
				ids = append(ids, source.ID)
			}
		}
		slices.Sort(ids)
		var parts []string
		target := ""
		for _, id := range slices.Compact(ids) {
			target = strconv.FormatInt(id, 10)
			parts = append(parts, target)
		}
		result.WriteString(body[cursor:q.start])
		result.WriteString(q.header(task, strings.Join(parts, ","), target))
		cursor = q.end
	}
	if cursor == 0 {
		return body
	}
	result.WriteString(body[cursor:])
	return result.String()
}

// An original and its quote can arrive in either order. Translate once more
// after every insert/deletion, inside the same transaction. Updating a local
// link is not a new edit and must not generate an event or change the clock.
func taskTraceFinishReferenceLinks(s *xorm.Session, taskID int64, local map[string]*TaskComment, events []TaskTraceTeamComment) error {
	taskTraceInheritReferenceTargets(events)
	for _, event := range events {
		row := local[event.ID]
		if row == nil || event.Deleted || len(event.References) == 0 {
			continue
		}
		body := event.References.localBody(row.Comment, taskID, local)
		if row.Comment == body {
			continue
		}
		row.Comment = body
		if _, err := s.ID(row.ID).Where("task_id = ?", taskID).NoAutoTime().Cols("comment").Update(row); err != nil {
			return fmt.Errorf("map shared progress reference: %w", err)
		}
	}
	return nil
}

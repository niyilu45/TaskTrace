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
	"slices"
	"sort"
	"strings"

	"golang.org/x/net/html"
)

// Newer clients name the versions they incorporated. Two still-live versions
// with a common predecessor are independent edits, even with different clocks.
// Numeric IDs remain local to one SQLite database.
type taskTraceRevision struct {
	row             *TaskComment
	day, author, id string
	parents         []string
}

type taskTraceRevisionIndex map[string]taskTraceRevision

func taskTraceParentVersions(heading *html.Node) []string {
	var ids []string
	for value := range strings.SplitSeq(taskTraceAttribute(heading, "data-tasktrace-team-merged"), ",") {
		if id := strings.TrimSpace(value); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func (index taskTraceRevisionIndex) ancestors(head taskTraceRevision) map[string]bool {
	pending := slices.Clone(head.parents)
	seen := map[string]bool{}
	for len(pending) > 0 {
		last := len(pending) - 1
		id := pending[last]
		pending = pending[:last]
		if seen[id] || id == head.id {
			continue
		}
		parent, exists := index[id]
		if exists && (parent.day != head.day || !taskTraceTeamMembersEqual(parent.author, head.author)) {
			continue
		}
		// A deleted ancestor still establishes a common origin without
		// restoring its text. A known different author or date never does.
		seen[id] = true
		if exists {
			pending = append(pending, parent.parents...)
		}
	}
	return seen
}

const taskTraceEmptyDayOrigin = "tasktrace-empty-day-v1"

// A guarded first save after deletion and an offline successor of the
// deleted version have no common parent left in the history. Keep both active
// without guessing at a missing base. Known foreign parents cannot qualify.
func (index taskTraceRevisionIndex) missingParent(parents map[string]bool) bool {
	for id := range parents {
		if _, known := index[id]; !known && id != taskTraceEmptyDayOrigin {
			return true
		}
	}
	return false
}

// Input is one author's unabsorbed revisions for one date. Keep the primary
// version last for its original digest. The display body is never a baseline.
func (index taskTraceRevisionIndex) branches(ids []string) []string {
	if len(ids) < 2 {
		return ids
	}
	sort.Slice(ids, func(i, j int) bool {
		left, right := index[ids[i]].row.Created.UnixMilli(), index[ids[j]].row.Created.UnixMilli()
		return left < right || (left == right && ids[i] < ids[j])
	})
	ids = slices.Compact(ids)
	last := ids[len(ids)-1]
	common := index.ancestors(index[last])
	if len(common) == 0 {
		return []string{last}
	}
	active := make([]string, 0, len(ids))
	missing := index.missingParent(common)
	for _, id := range ids[:len(ids)-1] {
		parents := index.ancestors(index[id])
		if (common[taskTraceEmptyDayOrigin] && index.missingParent(parents)) || (missing && parents[taskTraceEmptyDayOrigin]) {
			active = append(active, id)
			continue
		}
		for ancestor := range parents {
			if common[ancestor] {
				active = append(active, id)
				break
			}
		}
	}
	return append(active, last)
}

// Pick the unique nearest common version by parent links, not clock time.
// A deleted or ambiguous common parent still identifies concurrent revisions,
// but its body cannot be used to infer which paragraphs a writer removed.
func (index taskTraceRevisionIndex) mergeBase(ids []string) string {
	if len(ids) < 2 {
		return ""
	}
	common := index.ancestors(index[ids[0]])
	for _, id := range ids[1:] {
		parents := index.ancestors(index[id])
		for key := range common {
			if !parents[key] {
				delete(common, key)
			}
		}
		if len(common) == 0 {
			return ""
		}
	}
	older := map[string]bool{}
	for id := range common {
		for _, parent := range index[id].parents {
			older[parent] = true
		}
	}
	base := ""
	for id := range common {
		if older[id] {
			continue
		}
		if base != "" || index[id].row == nil {
			return ""
		}
		base = id
	}
	return base
}

func (index taskTraceRevisionIndex) reviewed(heading *html.Node, ids []string) bool {
	branches := index.branches(ids)
	if len(branches) < 2 {
		return true
	}
	submitted := taskTraceParentVersions(heading)
	for _, id := range branches {
		if !slices.Contains(submitted, id) {
			return false
		}
	}
	return true
}

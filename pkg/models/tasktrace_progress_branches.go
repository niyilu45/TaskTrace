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

// A new first save, an edit whose parent was deleted and a legacy edit
// pointing at archived history can all be live on the same author/day.
// Only use this evidence for connectivity, never invent a comparison body.
func (index taskTraceRevisionIndex) interrupted(id string) bool {
	parent, ok := index[id]
	return !ok || (parent.row != nil && parent.row.ProgressArchived)
}

func (index taskTraceRevisionIndex) ordered(ids []string) []string {
	sort.Slice(ids, func(i, j int) bool {
		left, right := index[ids[i]].row.Created.UnixMilli(), index[ids[j]].row.Created.UnixMilli()
		return left < right || (left == right && ids[i] < ids[j])
	})
	return slices.Compact(ids)
}

// Select the entire connected group of the newest version, not just direct
// siblings. A third device may have incorporated two different branches.
// Each ancestor bucket is visited once. The last row remains the raw digest
// target, and legacy records without any ancestry retain their old ordering.
func (index taskTraceRevisionIndex) branches(ids []string) []string {
	if len(ids) < 2 {
		return ids
	}
	ids = index.ordered(ids)
	newest := ids[len(ids)-1]
	if len(index[newest].parents) == 0 {
		return []string{newest}
	}
	origins := make(map[string][]string, len(ids))
	related := map[string][]string{}
	for _, id := range ids {
		disconnected := false
		for parent := range index.ancestors(index[id]) {
			related[parent] = append(related[parent], id)
			origins[id] = append(origins[id], parent)
			disconnected = disconnected || index.interrupted(parent)
		}
		if disconnected {
			// Empty IDs are never valid shared parents.
			related[""] = append(related[""], id)
			origins[id] = append(origins[id], "")
		}
	}
	seen := map[string]bool{newest: true}
	queue := []string{newest}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		for _, parent := range origins[current] {
			for _, peer := range related[parent] {
				if !seen[peer] {
					seen[peer] = true
					queue = append(queue, peer)
				}
			}
			delete(related, parent)
		}
	}
	return slices.DeleteFunc(ids, func(id string) bool { return !seen[id] })
}

// Eliminate ancestors by lineage, not timestamps: clocks can disagree and
// clients can include both immediate and transitive parents in their edits.
func (index taskTraceRevisionIndex) nearest(ids []string) ([]string, bool) {
	common := index.ancestors(index[ids[0]])
	for _, id := range ids[1:] {
		parents := index.ancestors(index[id])
		for key := range common {
			if !parents[key] {
				delete(common, key)
			}
		}
		if len(common) == 0 {
			return nil, true
		}
	}
	// Process all common predecessors, including any older than the nearest
	// layer. Never derive a comparison body from a partly cyclic graph.
	children := map[string]int{}
	for id := range common {
		for _, parent := range index[id].parents {
			if common[parent] {
				children[parent]++
			}
		}
	}
	var result []string
	for id := range common {
		if children[id] == 0 {
			result = append(result, id)
		}
	}
	queue := slices.Clone(result)
	for i := 0; i < len(queue); i++ {
		for _, parent := range index[queue[i]].parents {
			if common[parent] {
				children[parent]--
				if children[parent] == 0 {
					queue = append(queue, parent)
				}
			}
		}
	}
	return result, len(queue) == len(common)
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

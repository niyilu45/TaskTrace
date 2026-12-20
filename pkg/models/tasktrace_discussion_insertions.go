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
	"strings"

	"golang.org/x/net/html"
)

// When one writer appends C to AB and another changes AB to AXC, the
// second diff replaces B with both X and C. Split off the shared insertion
// so the existing merge of insertions at one gap sees both copies of C.
// Leave the base intact: a third writer may never have seen C.
func taskTraceAlignDiscussionInsertions(base []string, changes []taskTraceDiscussionChange) []taskTraceDiscussionChange {
	// The general diff stops at a one-block original. If that paragraph
	// survives exactly once between two additions, both gaps are known.
	for i, edit := range changes {
		if edit.end-edit.start != 1 || len(edit.replacement) < 3 {
			continue
		}
		anchor := base[edit.start]
		at := slices.Index(edit.replacement, anchor)
		if at > 0 && at+1 < len(edit.replacement) && !slices.Contains(edit.replacement[at+1:], anchor) && taskTraceNonblankParagraph(anchor) {
			changes[i] = taskTraceDiscussionChange{edit.start, edit.start, edit.writer, edit.replacement[:at]}
			changes = append(changes, taskTraceDiscussionChange{edit.end, edit.end, edit.writer, edit.replacement[at+1:]})
		}
	}

	additions := map[int][]string{}
	hasExpansion := false
	for _, edit := range changes {
		if edit.start != edit.end {
			hasExpansion = hasExpansion || len(edit.replacement) > edit.end-edit.start
			continue
		}
		if other, found := additions[edit.start]; found && !slices.Equal(other, edit.replacement) {
			additions[edit.start] = nil // conflicting insertions give no reliable anchor
			continue
		}
		additions[edit.start] = edit.replacement
	}
	if !hasExpansion || len(additions) == 0 {
		return changes
	}
	original := taskTraceUniquePositions(base)
	for gap, blocks := range additions {
		for _, block := range blocks {
			if _, moved := original[block]; moved || !taskTraceNonblankParagraph(block) {
				delete(additions, gap)
				break
			}
		}
	}

	var aligned []taskTraceDiscussionChange
	for _, edit := range changes {
		extra := len(edit.replacement) - (edit.end - edit.start)
		if edit.start == edit.end || extra <= 0 {
			aligned = append(aligned, edit)
			continue
		}
		before := taskTraceInsertionEdge(additions[edit.start], edit.replacement[:extra], original, true)
		after := taskTraceInsertionEdge(additions[edit.end], edit.replacement[len(edit.replacement)-extra:], original, false)
		// Never consume a replacement or choose between competing edges.
		if len(before)+len(after) > extra {
			aligned = append(aligned, edit)
			continue
		}
		if len(before) > 0 {
			aligned = append(aligned, taskTraceDiscussionChange{edit.start, edit.start, edit.writer, before})
		}
		edit.replacement = edit.replacement[len(before) : len(edit.replacement)-len(after)]
		aligned = append(aligned, edit)
		if len(after) > 0 {
			aligned = append(aligned, taskTraceDiscussionChange{edit.end, edit.end, edit.writer, after})
		}
	}
	return aligned
}

// A peer may have continued typing after both added C: AB -> ABCD and
// AB -> AXC. Separate the shared edge so the existing gap merge retains
// CD once. Only infer unequal runs for unique new plain paragraphs.
func taskTraceInsertionEdge(anchor, candidate []string, original map[string]int, left bool) []string {
	if len(anchor) == 0 {
		return nil
	}
	short, long := anchor, candidate
	if len(short) > len(long) {
		short, long = long, short
	}
	prefix := slices.Equal(long[:len(short)], short)
	suffix := slices.Equal(long[len(long)-len(short):], short)
	if len(anchor) <= len(candidate) && ((left && prefix) || (!left && suffix)) {
		return anchor
	}
	if !prefix && !suffix {
		return nil
	}
	seen := map[string]bool{}
	for _, block := range long {
		if _, exists := original[block]; exists || seen[block] || !strings.HasPrefix(block, "<p>") ||
			strings.Count(block, "<") != 2 || !taskTraceNonblankParagraph(block) {
			return nil
		}
		seen[block] = true
	}
	return candidate
}

// The input is a complete, rendered top-level element. Blank lines and
// structural blocks are not evidence of a shared text insertion.
func taskTraceNonblankParagraph(block string) bool {
	if (!strings.HasPrefix(block, "<p>") && !strings.HasPrefix(block, "<p ")) || !strings.HasSuffix(block, "</p>") {
		return false
	}
	z := html.NewTokenizer(strings.NewReader(block))
	for kind := z.Next(); kind != html.ErrorToken; kind = z.Next() {
		if kind == html.TextToken && strings.TrimSpace(string(z.Text())) != "" {
			return true
		}
	}
	return false
}

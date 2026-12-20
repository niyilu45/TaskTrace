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

// A line at the start or end has a unique anchor. Keep the published
// sequence first and preserve the order within each addition. An overlapping
// run, a moved photo or two insertions in the middle still need review.
func (layout *taskTraceParagraphLayout) joinEdgeLines(slot int, published string, edits []taskTraceParagraphEdit) (string, bool) {
	if slot != 0 && slot != 2*len(layout.original) {
		return "", false
	}
	result := published
	for _, edit := range edits {
		before, next := layout.aligned[edit.before][slot], layout.aligned[edit.after][slot]
		if before == next {
			continue
		}
		// A changed, nonempty gap can include a deletion or replacement
		// from a different baseline. It is not a new run of lines.
		if before != "" {
			return "", false
		}
		if strings.Contains(result, next) {
			continue
		}
		if strings.Contains(next, result) {
			result = next
		} else {
			result += next
		}
	}
	blocks, ok := taskTraceDiscussionBlocks(result)
	if !ok {
		return "", false
	}
	seen := map[string]bool{}
	photos := map[string]int{}
	for i, block := range blocks {
		if seen[block] || (!taskTraceNonblankParagraph(block) && !strings.Contains(block, "<img ")) ||
			!taskTraceCheckLinePhotos(block, i, photos) {
			return "", false
		}
		seen[block] = true
	}
	return result, true
}

// Daily history has no choice dialog. Keep complete alternatives whenever
// the same line was changed in incompatible ways.
func taskTraceMergeSoftLines(original string, choices [][]string) string {
	edits := make([]taskTraceParagraphEdit, 0, len(choices))
	for _, option := range choices {
		if len(option) != 1 {
			return ""
		}
		edits = append(edits, taskTraceParagraphEdit{before: original, after: option[0]})
	}
	plan, ok := taskTracePlanSoftLines(original, edits)
	if !ok || plan.disputed {
		return ""
	}
	return plan.base
}

// Apply independent insertions and removals to every conflict choice, even
// if the editor stored the whole note as a single paragraph.
func taskTracePlanSoftLines(shared string, changes []taskTraceParagraphEdit) (taskTraceParagraphPlan, bool) {
	return taskTracePlanLines(shared, changes, nil)
}

// Only notes can identify a picture and its caption as independent edits.
// Splitting a note into lines must not discard that information.
func taskTracePlanLines(shared string, changes []taskTraceParagraphEdit, refine taskTraceBlockPlanner) (taskTraceParagraphPlan, bool) {
	const br, boundary = "<br/>", "</p><p>"
	if len(changes) == 0 || (!strings.Contains(shared, br) && !slices.ContainsFunc(changes, func(edit taskTraceParagraphEdit) bool {
		return strings.Contains(edit.before, br) || strings.Contains(edit.after, br)
	})) {
		return taskTraceParagraphPlan{}, false
	}
	// Writers who synced at different times may start with different
	// versions of the disputed line. Align them to the published layout,
	// but compare each edit with its own starting point. With a common
	// original, keep that layout so simultaneous appends use the same gap.
	original := changes[0].before
	for _, edit := range changes[1:] {
		if edit.before != original {
			original = shared
			break
		}
	}
	original = taskTraceLineAnchor(original, shared, br, changes)
	layout := taskTraceParagraphLayout{
		positions: map[string]int{},
		aligned:   map[string][]string{},
		softLines: true,
	}
	opening := ""
	photos := map[string]int{}
	align := func(block string) []string {
		if known := layout.aligned[block]; known != nil {
			return known
		}
		open, parts := taskTraceInlineSlots(block, map[string]int{})
		if parts == nil || (opening != "" && opening != open) {
			return nil
		}
		opening = open
		var lines []string
		start := 0
		for i, token := range parts {
			if token == br {
				lines = append(lines, "<p>"+strings.Join(parts[start:i], "")+"</p>")
				start = i + 1
			}
		}
		lines = append(lines, "<p>"+strings.Join(parts[start:], "")+"</p>")
		slots := layout.alignBlocks(block, lines)
		if slots == nil || layout.moveStart != 0 {
			return nil
		}
		// A photo moving with an edited caption is not a stable line.
		for slot, content := range slots {
			if !strings.Contains(content, "<img") {
				continue
			}
			if !taskTraceCheckLinePhotos(content, slot, photos) {
				return nil
			}
		}
		return slots
	}
	if align(original) == nil || align(shared) == nil {
		return taskTraceParagraphPlan{}, false
	}
	for _, edit := range changes {
		if align(edit.before) == nil || align(edit.after) == nil {
			return taskTraceParagraphPlan{}, false
		}
	}
	plan, ok := layout.plan(shared, changes, refine)
	if !ok {
		return taskTraceParagraphPlan{}, false
	}
	render := func(blocks string) string {
		text := strings.ReplaceAll(blocks, boundary, "")
		if len(text) <= len("<p></p>") || strings.TrimSpace(html.UnescapeString(text[len("<p>"):len(text)-len("</p>")])) == "" {
			return ""
		}
		return opening + strings.ReplaceAll(blocks[len("<p>"):], boundary, br)
	}
	plan.base = render(plan.base)
	for i, choice := range plan.choices {
		plan.choices[i] = render(choice)
		if plan.choices[i] == "" {
			return taskTraceParagraphPlan{}, false
		}
	}
	return plan, plan.base != ""
}

func taskTraceCheckLinePhotos(content string, slot int, photos map[string]int) bool {
	tokens := html.NewTokenizer(strings.NewReader(content))
	for token := tokens.Next(); token != html.ErrorToken; token = tokens.Next() {
		if token != html.SelfClosingTagToken {
			continue
		}
		key := taskTraceInlineImageKey(tokens.Token())
		if previous, known := photos[key]; key == "" || (known && previous != slot) {
			return false
		}
		photos[key] = slot
	}
	return true
}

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
)

type taskTraceParagraphEdit struct {
	before, after string
}

// Compare canonical, complete paragraphs. A document has a slot for each
// existing paragraph and a gap before, between and after them. An insertion
// does not change the identity of the following paragraphs. Ambiguous moves,
// repeated blocks and mixed replacement/resize spans require manual review.
type taskTraceParagraphLayout struct {
	original           []string
	positions          map[string]int
	aligned            map[string][]string
	moveStart, moveEnd int
	pictureInsertion   bool
	softLines          bool
}

func (layout *taskTraceParagraphLayout) align(body string) []string {
	if cached := layout.aligned[body]; cached != nil {
		return cached
	}
	if body == "" || strings.Contains(body, "/attachments/") {
		return nil
	}
	blocks, ok := taskTraceDiscussionBlocks(body)
	if !ok || strings.Join(blocks, "") != body {
		return nil
	}
	return layout.alignBlocks(body, blocks)
}

func (layout *taskTraceParagraphLayout) alignBlocks(body string, blocks []string) []string {
	seen := map[string]bool{}
	for _, block := range blocks {
		if seen[block] || (!strings.HasPrefix(block, "<p>") && !strings.HasPrefix(block, "<p ") && taskTracePictureSource(block) == "") {
			return nil
		}
		seen[block] = true
	}
	if layout.original == nil {
		layout.original = blocks
	}
	slots := make([]string, 2*len(layout.original)+1)
	for i, block := range layout.original {
		slots[2*i+1] = block
	}
	edits := taskTraceSplitBlockChanges(nil, layout.original, blocks, 0)
	if layout.softLines && len(layout.original) == 1 && len(blocks) >= 3 {
		// A single surviving line can anchor additions on both sides.
		edits = taskTraceAlignDiscussionInsertions(layout.original, edits)
	}
	for _, edit := range edits {
		removed := edit.end - edit.start
		switch {
		case removed == 0:
			slots[2*edit.start] = strings.Join(edit.replacement, "")
			if edit.start > 0 && edit.start < len(layout.original) && strings.Contains(slots[2*edit.start], "<img ") {
				layout.pictureInsertion = true
			}
		case len(edit.replacement) == 0:
			for i := edit.start; i < edit.end; i++ {
				slots[2*i+1] = ""
			}
		case removed == len(edit.replacement):
			for i, block := range edit.replacement {
				slots[2*(edit.start+i)+1] = block
			}
		default:
			return nil
		}
	}
	// A known block moving between two fixed positions makes that entire
	// range indivisible. Moves into or out of a gap are ambiguous.
	index := 0
	for slot, content := range slots {
		for content != "" {
			if index >= len(blocks) || !strings.HasPrefix(content, blocks[index]) {
				return nil
			}
			block := blocks[index]
			if pos, known := layout.positions[block]; known && pos != slot {
				if pos%2 == 0 || slot%2 == 0 {
					return nil
				}
				if layout.moveStart == 0 {
					layout.moveStart = pos
				}
				layout.moveStart = min(layout.moveStart, pos, slot)
				layout.moveEnd = max(layout.moveEnd, pos, slot)
			}
			layout.positions[block] = slot
			content = content[len(block):]
			index++
		}
	}
	if index != len(blocks) {
		return nil
	}
	layout.aligned[body] = slots
	return slots
}

// Treat a reordered range as one unit. Competing edits to that range must
// travel together; changes outside it still belong in every alternative.
func (layout *taskTraceParagraphLayout) groupMoves() {
	if layout.moveStart == 0 {
		return
	}
	for _, slots := range layout.aligned {
		span := slots[layout.moveStart : layout.moveEnd+1]
		span[0] = strings.Join(span, "")
		clear(span[1:])
	}
}

// Multiple writers can insert at the same boundary. Preserve the published
// sequence, and recognize it inside a longer draft before adding new text.
// Never join a deletion with an insertion or guess about a partial overlap.
func (layout *taskTraceParagraphLayout) joinInsertions(slot int, published string, changes []taskTraceParagraphEdit) (string, bool) {
	if layout.softLines {
		return layout.joinEdgeLines(slot, published, changes)
	}
	var prefixes, suffixes []string
	current := published
	for _, change := range changes {
		before, after := layout.aligned[change.before][slot], layout.aligned[change.after][slot]
		if before == after {
			continue
		}
		if after == "" {
			return "", false
		}
		if before != "" {
			// A peer that already saw the new paragraphs may have edited
			// them while another writer was appending text to an older copy.
			if before != published || (current != published && current != after) {
				return "", false
			}
			current = after
			continue
		}
		if strings.Contains(published, after) {
			continue
		}
		if published != "" {
			if prefix, suffix, ok := strings.Cut(after, published); ok {
				prefixes = append(prefixes, prefix)
				suffixes = append(suffixes, suffix)
				continue
			}
		}
		suffixes = append(suffixes, after)
	}
	slices.Sort(prefixes)
	slices.Sort(suffixes)
	result := strings.Join(slices.Compact(prefixes), "") + current + strings.Join(slices.Compact(suffixes), "")
	blocks, ok := taskTraceDiscussionBlocks(result)
	if !ok {
		return "", false
	}
	seen := map[string]bool{}
	for _, block := range blocks {
		if seen[block] {
			return "", false
		}
		seen[block] = true
	}
	return result, true
}

type taskTraceParagraphPlan struct {
	base string
	// For each writer, include the same independent edits in their choice.
	choices                []string
	disputed, sharedChoice bool
}

// Match one replaced plain line at the edge of an otherwise identical
// sequence. An extra line may be on either side of the agreed text.
func taskTraceLineEdge(short, long, boundary string) (func(string) bool, bool) {
	plain := func(block string) bool {
		return strings.HasPrefix(block, "<p>") && strings.HasSuffix(block, "</p>") &&
			strings.Count(block, "<") == 2 && taskTraceNonblankParagraph(block)
	}
	if tail, ok := strings.CutPrefix(long, strings.TrimSuffix(short, "</p>")+boundary); ok {
		prefix := "<p>"
		if i := strings.LastIndex(short, boundary); i >= 0 {
			prefix = short[:i+len(boundary)]
		}
		return func(body string) bool {
			line, found := strings.CutPrefix(body, prefix)
			return found && plain("<p>"+line)
		}, plain("<p>" + tail)
	}
	if head, ok := strings.CutSuffix(long, boundary+strings.TrimPrefix(short, "<p>")); ok {
		suffix := "</p>"
		if i := strings.Index(short, boundary); i >= 0 {
			suffix = short[i:]
		}
		return func(body string) bool {
			line, found := strings.CutSuffix(body, suffix)
			return found && plain(line+"</p>")
		}, plain(head + "</p>")
	}
	return nil, false
}

// When a single replacement also has an extra line, an exact shorter
// draft can anchor the split. The same anchor recognizes the shorter edit
// after publication. Each writer still has to agree from their own baseline.
func taskTraceLineAnchor(original, shared, boundary string, changes []taskTraceParagraphEdit) string {
	short, long := changes[0].after, changes[0].after
	for _, edit := range changes[1:] {
		if len(edit.after) < len(short) {
			short = edit.after
		}
		if len(edit.after) > len(long) {
			long = edit.after
		}
	}
	if short == long {
		long = shared
	}
	matches, ok := taskTraceLineEdge(short, long, boundary)
	if !ok || !matches(short) || (shared != long && !matches(shared)) {
		return original
	}
	for _, edit := range changes {
		if !matches(edit.before) || edit.before == short || (edit.after != short && edit.after != long) {
			return original
		}
	}
	return short
}

func taskTraceAlignParagraphs(shared string, changes []taskTraceParagraphEdit) *taskTraceParagraphLayout {
	if len(changes) == 0 || (!strings.Contains(shared, "</p>") && !strings.Contains(shared, "<img ")) {
		return nil
	}
	// Use a deterministic original, including when different writers missed
	// different rounds of synchronization. Each edit still uses its own base.
	original := changes[0].before
	for _, change := range changes[1:] {
		if len(change.before) < len(original) || (len(change.before) == len(original) && change.before < original) {
			original = change.before
		}
	}
	original = taskTraceLineAnchor(original, shared, "</p><p>", changes)
	layout := taskTraceParagraphLayout{positions: map[string]int{}, aligned: map[string][]string{}}
	if layout.align(original) == nil {
		return nil
	}
	if layout.align(shared) == nil {
		return nil
	}
	for _, change := range changes {
		if layout.align(change.before) == nil || layout.align(change.after) == nil {
			return nil
		}
	}
	layout.groupMoves()
	if layout.pictureInsertion {
		layout.groupUnanchoredPictures()
	}
	return &layout
}

// Compare every writer to their own original and to the same published
// state, independently of the order of the snapshots.
func taskTracePlanParagraphs(shared string, changes []taskTraceParagraphEdit) (taskTraceParagraphPlan, bool) {
	return taskTracePlanBlocks(shared, changes, taskTracePlanSoftLines)
}

type taskTraceBlockPlanner func(string, []taskTraceParagraphEdit) (taskTraceParagraphPlan, bool)

// Only callers that know the structure inside a paragraph can refine its
// conflicts. Pass each writer's own original and keep their projected choices.
func taskTracePlanBlocks(shared string, changes []taskTraceParagraphEdit, refine taskTraceBlockPlanner) (taskTraceParagraphPlan, bool) {
	layout := taskTraceAlignParagraphs(shared, changes)
	if layout == nil {
		return taskTraceParagraphPlan{}, false
	}
	return layout.plan(shared, changes, refine)
}

func (layout *taskTraceParagraphLayout) plan(shared string, changes []taskTraceParagraphEdit, refine taskTraceBlockPlanner) (taskTraceParagraphPlan, bool) {
	var plan taskTraceParagraphPlan
	current := layout.aligned[shared]
	merged := slices.Clone(current)
	direct := make([]bool, len(merged))
	disputed := make([]bool, len(merged))
	changedShared := make([]bool, len(merged))
	for _, change := range changes {
		before, after := layout.aligned[change.before], layout.aligned[change.after]
		for i, value := range after {
			if value == before[i] {
				continue
			}
			if (direct[i] || changedShared[i]) && merged[i] != value {
				disputed[i] = true
			}
			if current[i] == before[i] {
				direct[i] = true
			} else {
				changedShared[i] = true
			}
			merged[i] = value
		}
	}
	variants := map[int][]string{}
	for i, conflict := range disputed {
		// A matching edit from the published line confirms an older draft.
		// Changing only a neighboring line cannot confirm it.
		if !conflict && (merged[i] == current[i] || direct[i]) {
			continue
		}
		merged[i], disputed[i] = current[i], true
		if i%2 == 0 {
			if added, ok := layout.joinInsertions(i, current[i], changes); ok {
				merged[i], disputed[i] = added, false
				continue
			}
		}
		if i%2 == 1 {
			if pictures, ok := layout.mergeInlinePictures(i, current[i], changes); ok {
				merged[i], disputed[i] = pictures, false
				continue
			}
			if refine != nil {
				edits := make([]taskTraceParagraphEdit, len(changes))
				for j, change := range changes {
					edits[j] = taskTraceParagraphEdit{layout.aligned[change.before][i], layout.aligned[change.after][i]}
				}
				if part, ok := refine(current[i], edits); ok {
					merged[i], disputed[i], changedShared[i] = part.base, part.disputed, part.sharedChoice
					if !part.disputed {
						continue
					}
					variants[i] = part.choices
				}
			}
		}
		plan.disputed = true
		plan.sharedChoice = plan.sharedChoice || changedShared[i]
	}
	plan.base = strings.Join(merged, "")
	if plan.base == "" {
		return taskTraceParagraphPlan{}, false
	}
	if plan.disputed {
		plan.choices = layout.choices(merged, disputed, changes, variants)
		if plan.choices == nil {
			return taskTraceParagraphPlan{}, false
		}
	}
	return plan, true
}

// Apply every independent edit to all choices, including the shared copy.
func (layout *taskTraceParagraphLayout) choices(merged []string, disputed []bool, changes []taskTraceParagraphEdit, variants map[int][]string) []string {
	choices := make([]string, len(changes))
	for writer, change := range changes {
		before, after := layout.aligned[change.before], layout.aligned[change.after]
		choice := slices.Clone(merged)
		for i, value := range after {
			if options := variants[i]; options != nil {
				choice[i] = options[writer]
			} else if disputed[i] && before[i] != value {
				choice[i] = value
			}
		}
		choices[writer] = strings.Join(choice, "")
		if choices[writer] == "" {
			return nil
		}
	}

	return choices
}

func taskTraceMergeParagraphs(shared string, changes []taskTraceParagraphEdit) (string, bool) {
	plan, ok := taskTracePlanParagraphs(shared, changes)
	if !ok || plan.disputed {
		return "", false
	}
	return plan.base, true
}

func taskTraceParagraphDeltaAccepted(before, after, accepted string) bool {
	if before == after || (!strings.Contains(accepted, "</p>") && !strings.Contains(accepted, "<img ")) {
		return false
	}
	value, ok := taskTraceMergeParagraphs(accepted, []taskTraceParagraphEdit{{before, after}})
	return ok && value == accepted
}

// Record paragraph subsets only for the permission-filtered participants
// in the current decision. An old snapshot must not re-apply a paragraph
// after a later edit, or acknowledge a different pending field.
func taskTraceRememberParagraphDeltas(manifest *TaskTraceTeamManifest, snapshots []TaskTraceTeamSnapshot, node, field, required, accepted string) bool {
	if field != "description" && !strings.HasPrefix(field, "outstanding:") {
		return false
	}
	changed := false
	for _, snapshot := range snapshots {
		if required != "" && snapshot.ResolutionAcks[node+":"+field] != required {
			continue
		}
		base, exists := snapshot.Base[node]
		if !exists || base.inferred {
			continue
		}
		task, ok := taskTraceTeamTaskMap(snapshot)[node]
		if !ok {
			continue
		}
		raw := taskTraceTeamFieldValue(task, field)
		previous := taskTraceTeamBaseValue(base, field)
		if previous == "" || raw == previous {
			continue
		}
		current := taskTraceTeamCanonicalFieldValue(task, field, raw)
		if current == accepted {
			continue
		}
		if field == "description" {
			before := taskTraceTeamCanonicalFieldValue(task, field, previous)
			if !taskTraceParagraphDeltaAccepted(before, current, accepted) {
				continue
			}
		} else if !taskTraceItemDeltaMatches(snapshot, task, field, current, accepted, true) {
			continue
		}
		key, fingerprint := taskTraceTeamFieldReceipt(snapshot, task, field)
		if manifest.AcceptedFields[key] == fingerprint {
			continue
		}
		if manifest.AcceptedFields == nil {
			manifest.AcceptedFields = map[string]string{}
		}
		manifest.AcceptedFields[key] = fingerprint
		changed = true
	}
	return changed
}

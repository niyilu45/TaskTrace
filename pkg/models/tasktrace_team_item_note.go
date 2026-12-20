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
	"strings"

	"golang.org/x/net/html"
)

// Refine only overlapping paragraphs. A note may have independent edits
// to a caption, an inline picture and the text in neighboring paragraphs.
func taskTracePlanItemNote(shared string, changes []taskTraceParagraphEdit) (taskTraceParagraphPlan, bool) {
	plan, ok := taskTracePlanBlocks(shared, changes, taskTracePlanNoteBlock)
	if ok || len(changes) == 0 {
		return plan, ok
	}
	// A first gallery has no original paragraph to align against.
	return taskTraceMergeNotePictures(shared, changes)
}

// Align inserted and removed lines first. With unchanged line counts we
// can also reconcile a caption and pictures inside a single line.
func taskTracePlanNoteBlock(shared string, changes []taskTraceParagraphEdit) (taskTraceParagraphPlan, bool) {
	const br, boundary = "<br/>", "</p><p>"
	breaks := strings.Count(shared, br)
	for _, edit := range changes {
		if strings.Count(edit.before, br) != breaks || strings.Count(edit.after, br) != breaks {
			return taskTracePlanLines(shared, changes, taskTraceMergeNotePictures)
		}
	}
	if breaks == 0 {
		return taskTraceMergeNotePictures(shared, changes)
	}
	lines := func(block string) string {
		if !strings.HasPrefix(block, "<p>") || !strings.HasSuffix(block, "</p>") || strings.Count(block, br) != breaks {
			return ""
		}
		for _, line := range strings.Split(block[len("<p>"):len(block)-len("</p>")], br) {
			if taskTraceNoteSlots("<p>"+line+"</p>") == nil {
				return ""
			}
		}
		return strings.ReplaceAll(block, br, boundary)
	}
	current := lines(shared)
	if current == "" {
		return taskTraceParagraphPlan{}, false
	}
	edits := make([]taskTraceParagraphEdit, len(changes))
	for i, change := range changes {
		edits[i] = taskTraceParagraphEdit{lines(change.before), lines(change.after)}
		if edits[i].before == "" || edits[i].after == "" {
			return taskTraceParagraphPlan{}, false
		}
	}
	plan, ok := taskTracePlanBlocks(current, edits, taskTraceMergeNotePictures)
	if !ok {
		return taskTraceParagraphPlan{}, false
	}
	plan.base = strings.ReplaceAll(plan.base, boundary, br)
	for i, choice := range plan.choices {
		plan.choices[i] = strings.ReplaceAll(choice, boundary, br)
	}
	return plan, true
}

// Even slots contain plain text and odd slots contain contiguous images.
// Reject styled/nested markup, duplicate photos and device-specific URLs.
func taskTraceNoteSlots(body string) []string {
	if !strings.HasPrefix(body, "<p>") || !strings.HasSuffix(body, "</p>") {
		return nil
	}
	text := body[len("<p>") : len(body)-len("</p>")]
	tokens := html.NewTokenizer(strings.NewReader(text))
	var slots []string
	seen := map[string]bool{}
	start, offset := 0, 0
	for token := tokens.Next(); token != html.ErrorToken; token = tokens.Next() {
		raw := tokens.Raw()
		photo := token == html.SelfClosingTagToken
		if photo {
			source := taskTracePictureSource(string(raw))
			if source == "" || seen[source] {
				return nil
			}
			seen[source] = true
		} else if token != html.TextToken {
			return nil
		}
		if photo != (len(slots)%2 == 1) {
			slots = append(slots, text[start:offset])
			start = offset
		}
		offset += len(raw)
	}
	if offset != len(text) {
		return nil
	}
	slots = append(slots, text[start:])
	if len(slots)%2 == 0 {
		slots = append(slots, "")
	}
	return slots
}

// Align only when each photo remains in the same group across versions.
func taskTraceAlignNotePictures(shared string, changes []taskTraceParagraphEdit) map[string][]string {
	values := []string{shared}
	for _, change := range changes {
		values = append(values, change.before, change.after)
	}
	layout := make(map[string][]string, len(values))
	var width int
	leading, trailing := true, true
	absent := map[string][]string{}
	for _, value := range values {
		if _, seen := layout[value]; seen {
			continue
		}
		slots := taskTraceNoteSlots(value)
		if len(slots) == 0 {
			return nil
		}
		layout[value] = slots
		width = max(width, len(slots))
		if len(slots) == 3 {
			// The plain text is an anchor for an insertion or last-image
			// removal. Do not infer a position from a different caption.
			caption := slots[0] + slots[2]
			if previous, ok := absent[caption]; ok && previous[0] != slots[0] {
				return nil
			}
			absent[caption] = []string{slots[0], "", slots[2]}
			leading = leading && slots[0] == "" && slots[2] != ""
			trailing = trailing && slots[2] == "" && slots[0] != ""
		}
	}
	if width < 3 {
		return nil
	}
	positions := map[string]int{}
	for value, slots := range layout {
		if len(slots) == 1 && width == 3 {
			// An image added at a paragraph edge can follow a renamed
			// caption. A split inside the text needs an exact anchor.
			switch {
			case leading && slots[0] != "":
				slots = []string{"", "", slots[0]}
			case trailing && slots[0] != "":
				slots = []string{slots[0], "", ""}
			default:
				slots = absent[slots[0]]
			}
			layout[value] = slots
		}
		if len(slots) != width {
			return nil
		}
		for i := 1; i < len(slots); i += 2 {
			for _, src := range taskTraceTeamAttachmentReference.FindAllString(slots[i], -1) {
				if pos := positions[src]; pos != 0 && pos != i {
					return nil // A photo moved between captions.
				}
				positions[src] = i
			}
		}
	}
	return layout
}

func taskTraceMergeNotePictures(shared string, changes []taskTraceParagraphEdit) (taskTraceParagraphPlan, bool) {
	var plan taskTraceParagraphPlan
	first := true
	for _, change := range changes {
		first = first && change.before == ""
	}
	if first {
		// No note existed. Only separate image additions have an unambiguous
		// union; two first text notes still need a review.
		value, ok := taskTraceMergeGallery(shared, changes)
		return taskTraceParagraphPlan{base: value}, ok
	}
	layout := taskTraceAlignNotePictures(shared, changes)
	if layout == nil {
		return plan, false
	}
	width := len(layout[shared])
	result := make([]string, width)
	disputed, competing := make([]bool, width), make([]bool, width)
	for i, published := range layout[shared] {
		result[i] = published
		for _, change := range changes {
			before, after := layout[change.before][i], layout[change.after][i]
			if before == after || after == published {
				continue
			}
			competing[i] = competing[i] || before != published
			disputed[i] = disputed[i] || competing[i] || (result[i] != published && result[i] != after)
			result[i] = after
		}
	}
	// Decide captions first, including captions that follow the pictures.
	captionWriters := make([]bool, len(changes))
	for i := 0; i < width; i += 2 {
		if disputed[i] {
			for j, change := range changes {
				captionWriters[j] = captionWriters[j] || layout[change.before][i] != layout[change.after][i]
			}
		}
	}
	for i, conflict := range disputed {
		if !conflict {
			continue
		}
		if i%2 == 1 {
			if gallery, ok := taskTraceNotePictureChoice(layout, shared, changes, captionWriters, i); ok {
				result[i], disputed[i] = gallery, false
				continue
			}
		}
		plan.disputed = true
		plan.sharedChoice = plan.sharedChoice || competing[i]
		result[i] = layout[shared][i]
	}
	plan.base = strings.Join(result, "")
	if plan.base == "" {
		return plan, false
	}
	plan.base = "<p>" + plan.base + "</p>"
	if plan.disputed {
		// A reviewer choosing between two replacements must keep an
		// independent caption edit (and conversely) in every alternative.
		parts := taskTraceParagraphLayout{aligned: layout}
		plan.choices = parts.choices(result, disputed, changes, nil)
		if plan.choices == nil {
			return plan, false
		}
		for i, choice := range plan.choices {
			plan.choices[i] = "<p>" + choice + "</p>"
		}
	}
	return plan, true
}

// Competing revisions that each change a caption and its pictures must
// keep their own pictures. Only a separate picture edit belongs in every
// choice, including the published version and both competing revisions.
func taskTraceNotePictureChoice(layout map[string][]string, shared string, changes []taskTraceParagraphEdit, captionWriters []bool, slot int) (string, bool) {
	var independent []taskTraceParagraphEdit
	paired := false
	for i, change := range changes {
		before, after := layout[change.before][slot], layout[change.after][slot]
		if before == after {
			continue
		}
		if captionWriters[i] {
			paired = true
			continue
		}
		independent = append(independent, taskTraceParagraphEdit{before, after})
	}
	if !paired {
		gallery, ok := taskTraceMergeNoteRun(layout[shared][slot], independent)
		if !ok && len(independent) > 1 {
			taskTraceProjectNoteRun(layout, shared, changes, slot)
		}
		return gallery, ok
	}
	if len(independent) == 0 {
		return "", false
	}

	// Normalize all baselines as well as the alternatives. If the picture
	// change cannot be applied everywhere, leave the original choices intact.
	updated := make(map[string]string, len(layout))
	for body, slots := range layout {
		pictures, ok := taskTraceMergeNoteRun(slots[slot], independent)
		if !ok {
			return "", false
		}
		updated[body] = pictures
	}
	for body, pictures := range updated {
		layout[body][slot] = pictures
	}
	return "", false
}

// Plan around a stable left edge so removing the last picture still
// leaves a paragraph. The original edits may be replayed on several choices.
const taskTraceNoteAnchor = "<p></p>"

func taskTraceMergeNoteRun(shared string, edits []taskTraceParagraphEdit) (string, bool) {
	if gallery, ok := taskTraceMergeGallery(shared, edits); ok {
		return gallery, true
	}
	anchored := make([]taskTraceParagraphEdit, len(edits))
	for i, edit := range edits {
		anchored[i] = taskTraceParagraphEdit{taskTraceNoteAnchor + edit.before, taskTraceNoteAnchor + edit.after}
	}
	joined, ok := taskTraceMergeParagraphs(taskTraceNoteAnchor+shared, anchored)
	if ok {
		return strings.CutPrefix(joined, taskTraceNoteAnchor)
	}
	if len(edits) == 1 {
		// A single original picture may now have additions on both sides.
		// The block aligner treats that as an ambiguous resize. Only remove
		// the exact unchanged run: note slots already exclude duplicate photos.
		edit := edits[0]
		if edit.after == "" && edit.before != "" {
			if prefix, suffix, found := strings.Cut(shared, edit.before); found {
				return prefix + suffix, true
			}
		}
		return taskTraceNoteEdgeAddition(shared, edit)
	}
	return "", false
}

// A device may append to a rejected version before receiving the decision.
// When the entire old group has been replaced, the block aligner cannot
// match it to a different number of photos. Only the new edge is an edit.
// Keep moves, replacements and partial overlaps for explicit review.
func taskTraceNoteEdgeAddition(shared string, edit taskTraceParagraphEdit) (string, bool) {
	if shared == "" || edit.before == "" {
		return "", false
	}
	prefix, suffix, ok := strings.Cut(edit.after, edit.before)
	if !ok || (prefix == "") == (suffix == "") {
		return "", false
	}
	for _, src := range taskTraceTeamAttachmentReference.FindAllString(edit.before, -1) {
		if strings.Contains(shared, src) {
			return "", false
		}
	}
	if strings.HasPrefix(shared, prefix) && strings.HasSuffix(shared, suffix) {
		return shared, true
	}
	for _, src := range taskTraceTeamAttachmentReference.FindAllString(prefix+suffix, -1) {
		if strings.Contains(shared, src) {
			return "", false
		}
	}
	return prefix + shared + suffix, true
}

// A conflict over one picture is not a conflict over its neighbors.
// Project independent additions/removals onto both replacements. Leave
// ambiguous positions and competing edits to the same picture for review.
func taskTraceProjectNoteRun(layout map[string][]string, shared string, changes []taskTraceParagraphEdit, slot int) {
	edits := make([]taskTraceParagraphEdit, len(changes))
	for i, change := range changes {
		before, after := layout[change.before][slot], layout[change.after][slot]
		edits[i] = taskTraceParagraphEdit{taskTraceNoteAnchor + before, taskTraceNoteAnchor + after}
	}
	plan, ok := taskTracePlanParagraphs(taskTraceNoteAnchor+layout[shared][slot], edits)
	if !ok || !plan.disputed {
		return
	}
	updated := map[string]string{shared: plan.base}
	for i, change := range changes {
		if published, exists := updated[change.after]; exists && published != plan.choices[i] {
			return
		}
		updated[change.after] = plan.choices[i]
	}
	for body, pictures := range updated {
		layout[body][slot] = strings.TrimPrefix(pictures, taskTraceNoteAnchor)
	}
}

// A late writer may see a single published caption with pictures from
// several authors. Read only surviving activity for this item from the
// same permission-filtered snapshots used for the conflict.
func taskTraceNoteHistory(snapshots []TaskTraceTeamSnapshot, node, item string) map[string]TaskTraceTeamComment {
	events := map[string]TaskTraceTeamComment{}
	for _, snapshot := range snapshots {
		task := taskTraceTeamTaskMap(snapshot)[node]
		for _, c := range task.Comments {
			if c.ID == "" {
				continue
			}
			if !c.Deleted && strings.Contains(c.Body, taskTraceOutstandingActivityType) && strings.Contains(c.Body, "<img ") {
				c.Body = taskTraceTeamCanonicalAttachmentPaths(c.Body, task.Attachments)
			}
			if old, ok := events[c.ID]; !ok || taskTraceTeamCommentEventSupersedes(c, old) {
				events[c.ID] = c
			}
		}
	}
	for id, c := range events {
		if c.Deleted || !strings.Contains(c.Body, "<img ") || taskTraceActivityItem(c.Body) != item {
			delete(events, id)
		}
	}
	return events
}

// Only consider a single picture line with unchanged surroundings. History
// must match the entire old note, not just a caption that might occur twice.
type taskTracePictureLine struct {
	prefix, suffix string
}

func taskTraceFindPictureLine(body string) (taskTracePictureLine, bool) {
	if !strings.HasPrefix(body, "<p>") || !strings.HasSuffix(body, "</p>") {
		return taskTracePictureLine{}, false
	}
	inner := body[len("<p>") : len(body)-len("</p>")]
	lines := strings.Split(strings.ReplaceAll(inner, "<br/>", "</p><p>"), "</p><p>")
	var scope taskTracePictureLine
	for _, line := range lines {
		if taskTraceNoteSlots("<p>"+line+"</p>") == nil {
			return taskTracePictureLine{}, false
		}
		if !strings.Contains(line, "<img ") {
			continue
		}
		if scope.prefix != "" {
			return taskTracePictureLine{}, false
		}
		scope.prefix, scope.suffix, _ = strings.Cut(body, line)
	}
	return scope, scope.prefix != ""
}

func (scope taskTracePictureLine) slots(value string) []string {
	content, ok := strings.CutPrefix(value, scope.prefix)
	if !ok {
		return nil
	}
	content, ok = strings.CutSuffix(content, scope.suffix)
	if !ok {
		return nil
	}
	return taskTraceNoteSlots("<p>" + content + "</p>")
}

// Reconstruct an independent addition only when the originating edits
// explain every published picture. Never copy HTML from history: the live
// paragraph determines the pictures, their attributes and their order.
func (scope taskTracePictureLine) publishedPictures(events map[string]TaskTraceTeamComment, original string, before, shared []string) (string, bool) {
	const (
		separate = 1
		paired   = 2
	)
	sources := map[string]int{}
	for _, event := range events {
		added, fields, ok := taskTraceReviewSnapshot(event.Body)
		if !ok || added || fields["before"] != original {
			continue
		}
		slots := scope.slots(fields["after"])
		if !taskTraceSamePictureEdge(slots, shared) {
			continue
		}
		var kind int
		caption := slots[0] + slots[2]
		switch {
		case caption == before[0]+before[2] && strings.HasPrefix(slots[1], before[1]):
			kind = separate
		case caption == shared[0]+shared[2]:
			kind = paired
		default:
			continue
		}
		for _, src := range taskTraceTeamAttachmentReference.FindAllString(slots[1], -1) {
			sources[src] |= kind
		}
	}
	var extra strings.Builder
	hasPair := false
	blocks, ok := taskTraceDiscussionBlocks(shared[1])
	if !ok {
		return "", false
	}
	for _, block := range blocks {
		switch sources[taskTracePictureSource(block)] {
		case separate:
			// With a pre-existing image only a proven append to the
			// original may follow the one-for-one replacement.
			if before[1] != "" && !hasPair {
				return "", false
			}
			extra.WriteString(block)
		case paired:
			if before[1] != "" && hasPair {
				return "", false
			}
			hasPair = true
		default:
			return "", false // Unknown or reused in two different revisions.
		}
	}
	return extra.String(), hasPair
}

func taskTraceSamePictureEdge(parts, shared []string) bool {
	return len(parts) == 3 && (parts[0] == "") == (shared[0] == "") && (parts[2] == "") == (shared[2] == "")
}

func taskTraceKeepPublishedPictures(plan *taskTraceParagraphPlan, snapshots []TaskTraceTeamSnapshot, node, field string, changes []taskTraceParagraphEdit) {
	if !plan.disputed || len(changes) == 0 || len(plan.choices) != len(changes) || !strings.Contains(plan.base, "<img ") {
		return
	}
	scope, ok := taskTraceFindPictureLine(plan.base)
	if !ok {
		return
	}
	shared := scope.slots(plan.base)
	before := scope.slots(changes[0].before)
	if len(shared) != 3 || (shared[0] != "" && shared[2] != "") {
		return
	}
	if len(before) == 1 {
		if shared[0]+shared[2] == before[0] {
			return
		}
		before = []string{before[0], "", ""}
	} else {
		if !taskTraceSamePictureEdge(before, shared) || strings.Count(shared[1], "<img ") < 2 {
			return
		}
		if source := taskTracePictureSource(before[1]); source == "" || strings.Contains(shared[1], source) {
			return
		}
	}
	competingPictures := false
	captionOnly := make([]bool, len(changes))
	for i, change := range changes {
		if change.before != changes[0].before {
			return // No common original caption.
		}
		parts := scope.slots(change.after)
		captionOnly[i] = before[1] == "" && len(parts) == 1
		if taskTraceSamePictureEdge(parts, shared) && parts[1] != shared[1] {
			caption := parts[0] + parts[2]
			competingPictures = competingPictures || (caption != before[0]+before[2] && caption != shared[0]+shared[2])
		}
	}
	if !competingPictures && strings.Count(plan.base, "<img ") < 2 {
		return
	}
	events := taskTraceNoteHistory(snapshots, node, strings.TrimPrefix(field, "outstanding:"))
	extra, known := scope.publishedPictures(events, changes[0].before, before, shared)
	if !known {
		return
	}
	for i, choice := range plan.choices {
		parts := scope.slots(choice)
		if !taskTraceSamePictureEdge(parts, shared) {
			continue
		}
		if before[1] != "" && (taskTracePictureSource(parts[1]) == "" || parts[1] == before[1]) {
			continue
		}
		// A late caption-only alternative must not silently inherit the
		// picture bound to the published caption. Keep stand-alone additions.
		if competingPictures && parts[1] == shared[1] && captionOnly[i] {
			plan.choices[i] = scope.prefix + parts[0] + extra + parts[2] + scope.suffix
			continue
		}
		if pictures, ok := taskTraceMergeGallery(parts[1], []taskTraceParagraphEdit{{after: extra}}); ok {
			plan.choices[i] = scope.prefix + parts[0] + pictures + parts[2] + scope.suffix
		}
	}
}

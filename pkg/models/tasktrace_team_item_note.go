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

// Try the normal paragraph merge first. A single note paragraph may contain
// separate edits to a caption and to one or more groups of inline pictures.
func taskTracePlanItemNote(shared string, changes []taskTraceParagraphEdit) (taskTraceParagraphPlan, bool) {
	plan, ok := taskTracePlanParagraphs(shared, changes)
	if ok && !plan.disputed || len(changes) == 0 {
		return plan, ok
	}
	if merged, safe := taskTraceMergeNotePictures(shared, changes); safe {
		return merged, true
	}
	return plan, ok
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
		plan.choices = parts.choices(result, disputed, changes)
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
		return taskTraceMergeNoteRun(layout[shared][slot], independent)
	}
	if len(independent) == 0 {
		return "", false
	}

	// Normalize all baselines as well as the alternatives. If the picture
	// change cannot be applied everywhere, leave the original choices intact.
	updated := make(map[string]string, len(layout))
	for body, slots := range layout {
		pictures, ok := taskTraceMergeGallery(slots[slot], independent)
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

// When the last image was removed, the surrounding paragraph still exists.
// Anchor the gallery to its left edge so the block merger can distinguish an
// appended picture from a competing replacement of the deleted one.
func taskTraceMergeNoteRun(shared string, edits []taskTraceParagraphEdit) (string, bool) {
	if gallery, ok := taskTraceMergeGallery(shared, edits); ok {
		return gallery, true
	}
	const left = "<p></p>"
	missing := shared == ""
	for i, edit := range edits {
		missing = missing || edit.after == ""
		edits[i] = taskTraceParagraphEdit{left + edit.before, left + edit.after}
	}
	if !missing {
		return "", false
	}
	joined, ok := taskTraceMergeParagraphs(left+shared, edits)
	if !ok {
		return "", false
	}
	return strings.CutPrefix(joined, left)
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

// Reconstruct an independent addition only when the originating edits
// explain every published picture. Never copy HTML from history: the live
// paragraph determines the pictures, their attributes and their order.
func taskTracePublishedPictures(events map[string]TaskTraceTeamComment, before string, shared []string) string {
	const (
		separate = 1
		paired   = 2
	)
	sources := map[string]int{}
	for _, event := range events {
		added, fields, ok := taskTraceReviewSnapshot(event.Body)
		if !ok || added || fields["before"] != "<p>"+before+"</p>" {
			continue
		}
		slots := taskTraceNoteSlots(fields["after"])
		if !taskTraceSamePictureEdge(slots, shared) {
			continue
		}
		var kind int
		switch slots[0] + slots[2] {
		case before:
			kind = separate
		case shared[0] + shared[2]:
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
		return ""
	}
	for _, block := range blocks {
		switch sources[taskTracePictureSource(block)] {
		case separate:
			extra.WriteString(block)
		case paired:
			hasPair = true
		default:
			return "" // Unknown or reused in two different revisions.
		}
	}
	if !hasPair {
		return ""
	}
	return extra.String()
}

func taskTraceSamePictureEdge(parts, shared []string) bool {
	return len(parts) == 3 && (parts[0] == "") == (shared[0] == "") && (parts[2] == "") == (shared[2] == "")
}

func taskTraceKeepPublishedPictures(plan *taskTraceParagraphPlan, snapshots []TaskTraceTeamSnapshot, node, field string, changes []taskTraceParagraphEdit) {
	if !plan.disputed || len(changes) == 0 || strings.Count(plan.base, "<img ") < 2 {
		return
	}
	shared := taskTraceNoteSlots(plan.base)
	before := taskTraceNoteSlots(changes[0].before)
	if len(shared) != 3 || len(before) != 1 || (shared[0] != "" && shared[2] != "") || shared[0]+shared[2] == before[0] {
		return
	}
	for _, change := range changes {
		if change.before != changes[0].before {
			return // No common original caption.
		}
	}
	events := taskTraceNoteHistory(snapshots, node, strings.TrimPrefix(field, "outstanding:"))
	extra := taskTracePublishedPictures(events, before[0], shared)
	if extra == "" {
		return
	}
	for i, choice := range plan.choices {
		parts := taskTraceNoteSlots(choice)
		if !taskTraceSamePictureEdge(parts, shared) {
			continue
		}
		if pictures, ok := taskTraceMergeGallery(parts[1], []taskTraceParagraphEdit{{after: extra}}); ok {
			plan.choices[i] = "<p>" + parts[0] + pictures + parts[2] + "</p>"
		}
	}
}

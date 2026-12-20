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
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

// Attachment numbers are local to a single computer. Only an image already
// mapped to a shared blob can be used as an independent merge unit.
var taskTracePictureDigest = regexp.MustCompile(`^tasktrace-team-attachment:[0-9a-f]{64}$`)

func taskTracePictureSource(block string) string {
	tokenizer := html.NewTokenizer(strings.NewReader(block))
	if tokenizer.Next() != html.SelfClosingTagToken || len(tokenizer.Raw()) != len(block) {
		return ""
	}
	tag := tokenizer.Token()
	if tag.Data != "img" {
		return ""
	}
	var source string
	for _, attribute := range tag.Attr {
		switch attribute.Key {
		case "src":
			if source != "" || !taskTracePictureDigest.MatchString(attribute.Val) {
				return ""
			}
			source = attribute.Val
		case "data-src", "srcset":
			return ""
		}
	}
	return source
}

// The two editors use both plain img tags and one paragraph per picture.
// Never split through an inline caption, nested styles or arbitrary markup.
func taskTraceTitleAndPictures(value string) ([2]string, bool) {
	start := strings.Index(value, "<img ")
	if start < 0 {
		return [2]string{value, ""}, true
	}
	if strings.HasSuffix(value[:start], "<p>") {
		start -= len("<p>")
	}
	pictures := value[start:]
	blocks, ok := taskTraceDiscussionBlocks(pictures)
	if !ok || strings.Join(blocks, "") != pictures {
		return [2]string{}, false
	}
	seen := map[string]bool{}
	for _, block := range blocks {
		key := taskTraceGalleryImage(block)
		if key == "" || seen[key] {
			return [2]string{}, false
		}
		seen[key] = true
	}
	return [2]string{value[:start], pictures}, true
}

// Treat an empty original gallery as one insertion point. Independent
// additions preserve the order within each batch. A picture already synced
// from another device must not be appended twice, even with a different alt.
func taskTraceMergeGallery(shared string, changes []taskTraceParagraphEdit) (string, bool) {
	var edits []taskTraceParagraphEdit
	var additions []string
	for _, change := range changes {
		if change.before == change.after {
			continue
		}
		edits = append(edits, change)
		if change.before == "" {
			additions = append(additions, change.after)
		}
	}
	if len(edits) != len(additions) {
		return taskTraceMergeParagraphs(shared, edits)
	}
	slices.Sort(additions)
	seen := map[string]bool{}
	var result strings.Builder
	for _, gallery := range append([]string{shared}, additions...) {
		if gallery == "" {
			continue
		}
		blocks, ok := taskTraceDiscussionBlocks(gallery)
		if !ok {
			return "", false
		}
		for _, block := range blocks {
			key := taskTraceGalleryImage(block)
			if key == "" {
				return "", false
			}
			if !seen[key] {
				result.WriteString(block)
				seen[key] = true
			}
		}
	}
	return result.String(), true
}

// Only merge batches added after an unchanged gallery. A common picture
// anchors the preceding additions, even when its wrapper or alt differs.
// Keep the published markup and ask for review if two orders disagree.
func taskTraceMergeTitleGallery(shared string, changes []taskTraceParagraphEdit) (string, bool) {
	var batches []string
	for _, change := range changes {
		if change.before == change.after {
			continue
		}
		if !strings.HasPrefix(change.after, change.before) || !strings.HasPrefix(shared, change.before) {
			return taskTraceMergeGallery(shared, changes)
		}
		// Keep the original prefix as an ordering constraint when another
		// writer started from a shorter version of this same gallery.
		batches = append(batches, change.after)
	}
	slices.Sort(batches)
	var order []string
	pictures := map[string]string{}
	for _, batch := range append([]string{shared}, batches...) {
		if batch == "" {
			continue
		}
		blocks, ok := taskTraceDiscussionBlocks(batch)
		if !ok {
			return "", false
		}
		var merged, pending []string
		for _, block := range blocks {
			key := taskTraceGalleryImage(block)
			if key == "" {
				return "", false
			}
			if _, seen := pictures[key]; !seen {
				pictures[key] = block
				pending = append(pending, key)
				continue
			}
			at := slices.Index(order, key)
			if at < 0 {
				return "", false
			}
			merged = append(merged, order[:at]...)
			merged = append(merged, pending...)
			merged = append(merged, key)
			order = order[at+1:]
			pending = pending[:0]
		}
		merged = append(merged, order...)
		merged = append(merged, pending...)
		order = merged
	}
	var result strings.Builder
	for _, key := range order {
		result.WriteString(pictures[key])
	}
	return result.String(), true
}

func taskTraceGalleryImage(block string) string {
	if strings.HasPrefix(block, "<p>") && strings.HasSuffix(block, "</p>") {
		block = block[3 : len(block)-4]
	}
	return taskTracePictureSource(block)
}

// An insertion between old photos has no reliable position if another
// version replaced the entire group. Keep the two runs as alternatives,
// regardless of which arrived first. Edge additions stay outside the group.
func (layout *taskTraceParagraphLayout) groupUnanchoredPictures() {
	for start := 0; start < len(layout.original); {
		end := start
		original := map[string]bool{}
		for end < len(layout.original) {
			src := taskTraceGalleryImage(layout.original[end])
			if src == "" {
				break
			}
			original[src] = true
			end++
		}
		if end-start >= 2 {
			first, last := 2*start+1, 2*end-1
			inserted, replaced := false, false
			for _, slots := range layout.aligned {
				anchored, hasPhotos := false, false
				for i := first; i <= last; i += 2 {
					src := taskTraceGalleryImage(slots[i])
					anchored = anchored || original[src]
					hasPhotos = hasPhotos || src != ""
					inserted = inserted || i < last && strings.Contains(slots[i+1], "<img ")
				}
				replaced = replaced || hasPhotos && !anchored
			}
			if inserted && replaced {
				for _, slots := range layout.aligned {
					span := slots[first : last+1]
					span[0] = strings.Join(span, "")
					clear(span[1:])
				}
			}
		}
		start = end + 1
	}
}

// Keep the public "content" choice intact. Internally compare the title and
// its trailing gallery separately so renaming an item cannot remove a photo.
// Each alternative must carry the other writers' independent contributions.
func taskTracePlanTitle(shared string, changes []taskTraceParagraphEdit) (taskTraceParagraphPlan, bool) {
	var plan taskTraceParagraphPlan
	base, ok := taskTraceTitleAndPictures(shared)
	if !ok || len(changes) == 0 {
		return plan, false
	}
	merged := base
	var fields [2][]taskTraceParagraphEdit
	var disputed, competing [2]bool
	hasPictures := base[1] != ""
	for _, edit := range changes {
		before, validBefore := taskTraceTitleAndPictures(edit.before)
		after, validAfter := taskTraceTitleAndPictures(edit.after)
		if !validBefore || !validAfter {
			return plan, false
		}
		hasPictures = hasPictures || before[1] != "" || after[1] != ""
		for i, value := range after {
			fields[i] = append(fields[i], taskTraceParagraphEdit{before[i], value})
			if before[i] == value || base[i] == value {
				continue
			}
			if base[i] != before[i] {
				competing[i], disputed[i] = true, true
			} else if merged[i] != base[i] && merged[i] != value {
				disputed[i] = true
			}
			merged[i] = value
		}
	}
	if !hasPictures {
		return plan, false
	}
	if disputed[1] {
		if gallery, ok := taskTraceMergeTitleGallery(base[1], fields[1]); ok {
			merged[1], disputed[1], competing[1] = gallery, false, false
		}
	}
	for i := range disputed {
		if disputed[i] {
			merged[i] = base[i]
			plan.disputed = true
			plan.sharedChoice = plan.sharedChoice || competing[i]
		}
	}
	plan.base = merged[0] + merged[1]
	if plan.base == "" {
		return taskTraceParagraphPlan{}, false
	}
	if plan.disputed {
		for j := range changes {
			variant := merged
			for i, conflict := range disputed {
				if change := fields[i][j]; conflict && change.before != change.after {
					variant[i] = change.after
				}
			}
			if variant[0]+variant[1] == "" {
				return taskTraceParagraphPlan{}, false
			}
			plan.choices = append(plan.choices, variant[0]+variant[1])
		}
	}
	return plan, true
}

// An inline gallery can be merged like a list of top-level images when the
// text on both sides has not moved. Do not guess the boundary if it vanished
// or the writer changed text interspersed between pictures.
func (layout *taskTraceParagraphLayout) mergeInlinePictures(slot int, shared string, changes []taskTraceParagraphEdit) (string, bool) {
	if !strings.HasPrefix(shared, "<p") {
		return "", false
	}
	first, last := strings.Index(shared, "<img "), strings.LastIndex(shared, "<img ")
	if first < 0 {
		return "", false
	}
	end := strings.Index(shared[last:], "/>")
	if end < 0 {
		return "", false
	}
	prefix, suffix := shared[:first], shared[last+end+2:]
	run := func(block string) string {
		if len(block) <= len(prefix)+len(suffix) || !strings.HasPrefix(block, prefix) || !strings.HasSuffix(block, suffix) {
			return ""
		}
		group := block[len(prefix) : len(block)-len(suffix)]
		parts, ok := taskTraceTitleAndPictures(group)
		if !ok || parts[0] != "" || strings.Contains(group, "<p") {
			return ""
		}
		return group
	}
	original := run(shared)
	if original == "" {
		return "", false
	}
	var edits []taskTraceParagraphEdit
	for _, change := range changes {
		before, after := layout.aligned[change.before][slot], layout.aligned[change.after][slot]
		if before == after {
			continue
		}
		left, right := run(before), run(after)
		if left == "" || right == "" {
			return "", false
		}
		edits = append(edits, taskTraceParagraphEdit{left, right})
	}
	value, ok := taskTraceMergeParagraphs(original, edits)
	if !ok {
		return "", false
	}
	return prefix + value + suffix, true
}

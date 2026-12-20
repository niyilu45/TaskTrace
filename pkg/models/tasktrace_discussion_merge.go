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
	"sort"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// Discussions and in-place corrections to a daily revision share the same
// edit clock. New daily versions have distinct IDs and retain their ancestry.
// Track only actual changes since publication, never the receiving device's
// local row ID, attachment URLs, clock or the number of polls.
type taskTraceDiscussionEdits map[string]uint64

func (edits taskTraceDiscussionEdits) next(device string) taskTraceDiscussionEdits {
	if device == "" {
		return edits
	}
	next := make(taskTraceDiscussionEdits, len(edits)+1)
	maps.Copy(next, edits)
	next[device]++
	return next
}

func (edits taskTraceDiscussionEdits) includes(other taskTraceDiscussionEdits) bool {
	for device, counter := range other {
		if edits[device] < counter {
			return false
		}
	}
	return true
}

func taskTraceDiscussionBody(body string) bool {
	return taskTraceActivityItem(body) == "" && !taskTraceTeamIsOutstanding(body)
}

// Report an edit reverted before publication. The later SQLite timestamp
// must not supersede a remote edit or deletion of the unchanged original.
func (row *TaskTraceTeamComment) trackDiscussionChange(old TaskTraceTeamComment, files, priorFiles []TaskTraceTeamAttachment, device string, now time.Time) bool {
	changed := row.Body != old.Body && taskTraceTeamCanonicalAttachmentPaths(row.Body, files) != taskTraceTeamCanonicalAttachmentPaths(old.Body, priorFiles)
	if !changed && !old.Updated.IsZero() {
		reverted := row.Updated.After(old.Updated)
		row.Updated = old.Updated
		return reverted
	}
	if changed && taskTraceDiscussionBody(row.Body) && taskTraceDiscussionBody(old.Body) {
		row.Edits = old.Edits.next(device)
	}
	if changed && !row.Updated.After(old.Updated) {
		row.Updated = taskTraceNextCommentTime(old.Updated, now)
	}
	return false
}

// Use the same observed event time when applying the merge to SQLite.
func (projection taskTraceTeamCommentProjection) eventTime(id string, stored time.Time) time.Time {
	if prior, ok := projection.revertedTimes[id]; ok {
		return prior
	}
	return stored
}

type taskTraceDiscussionHeads []TaskTraceTeamComment

// Keep only independent edits. In particular, a stale third device may still
// carry one side of an edit that two other devices already combined.
func (heads taskTraceDiscussionHeads) add(change TaskTraceTeamComment) taskTraceDiscussionHeads {
	for i, head := range heads {
		if head.Edits.includes(change.Edits) {
			if change.Edits.includes(head.Edits) && taskTraceTeamCommentEventSupersedes(change, head) {
				heads[i] = change
			}
			return heads
		}
	}
	heads = slices.DeleteFunc(heads, func(head TaskTraceTeamComment) bool {
		return change.Edits.includes(head.Edits)
	})
	return append(heads, change)
}

// A legacy peer cannot supply a revision vector. Its newer publication
// can still be distinguished from this device's unsent edit when both
// started after the same last observed version. Do not infer concurrency
// from an old copy, or when this device only received an update.
func (heads taskTraceDiscussionHeads) withLegacy(base, remote TaskTraceTeamComment, device string) (taskTraceDiscussionHeads, bool) {
	if device == "" || base.Deleted || !remote.Updated.After(base.Updated) ||
		remote.Body == base.Body || !taskTraceDiscussionBody(base.Body) ||
		(!remote.Deleted && !taskTraceDiscussionBody(remote.Body)) {
		return heads, false
	}
	for _, head := range heads {
		if head.Edits[device] > base.Edits[device] && head.Edits.includes(base.Edits) {
			remote.Edits = base.Edits.next("legacy")
			return heads.add(remote), true
		}
	}
	return heads, false
}

func (heads taskTraceDiscussionHeads) merge(latest, base TaskTraceTeamComment) TaskTraceTeamComment {
	// Unversioned writers retain their prior timestamp-based ordering.
	if len(heads) < 2 || len(latest.Edits) == 0 {
		return latest
	}
	// File enumeration order and local attachment IDs differ across PCs.
	sort.Slice(heads, func(i, j int) bool {
		a, _ := json.Marshal(heads[i].Edits)
		b, _ := json.Marshal(heads[j].Edits)
		return string(a) < string(b)
	})
	result := latest
	result.Edits = taskTraceDiscussionEdits{}
	// Advance past all input clocks, including an offline client ahead of us.
	result.Updated = latest.Updated.Truncate(time.Second).Add(time.Second)
	var quotes taskTraceQuoteMerge
	for _, head := range heads {
		quotes.observe(head)
	}
	quotes.observe(base)
	bodies := make([]string, 0, len(heads))
	for _, head := range heads {
		for device, version := range head.Edits {
			result.Edits[device] = max(result.Edits[device], version)
		}
		if head.Deleted {
			result.Deleted = true
		}
		if !head.Edits.includes(base.Edits) || base.Deleted {
			base = TaskTraceTeamComment{}
		}
		body := quotes.comparable(taskTraceTeamCommentContent(head.Body))
		if !slices.Contains(bodies, body) {
			bodies = append(bodies, body)
		}
	}
	// Do not recreate an explicitly removed discussion from a concurrent
	// offline edit. An intentional undo receives a new revision.
	if result.Deleted {
		result.Body = ""
		result.References = nil
		return result
	}
	merged := taskTraceCombineDiscussion(quotes.comparable(taskTraceTeamCommentContent(base.Body)), bodies)
	result.References = quotes.remaining(merged)
	result.Body = taskTraceTeamAddMarker(merged, result.ID, result.Author)
	return result
}

// Only split complete top-level elements. A table, list or formatted
// paragraph is indivisible. Never splice raw HTML at a byte offset.
func taskTraceDiscussionBlocks(body string) ([]string, bool) {
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return nil, false
	}
	var container *html.Node
	taskTraceWalk(doc, func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "body" {
			container = n
		}
	})
	if container == nil {
		return nil, false
	}
	var blocks []string
	for n := container.FirstChild; n != nil; n = n.NextSibling {
		if n.Type == html.TextNode && strings.TrimSpace(n.Data) == "" {
			continue
		}
		if n.Type != html.ElementNode {
			return nil, false
		}
		var block strings.Builder
		if html.Render(&block, n) != nil {
			return nil, false
		}
		blocks = append(blocks, block.String())
	}
	return blocks, len(blocks) > 0
}

type taskTraceDiscussionChange struct {
	start, end, writer int
	replacement        []string
}

// Trim common edges, retaining the original coordinates of the replacement.
func taskTraceBlockChange(base, blocks []string, offset, writer int) taskTraceDiscussionChange {
	first, last, tail := 0, len(base), len(blocks)
	for first < last && first < tail && base[first] == blocks[first] {
		first++
	}
	for last > first && tail > first && base[last-1] == blocks[tail-1] {
		last--
		tail--
	}
	return taskTraceDiscussionChange{offset + first, offset + last, writer, blocks[first:tail]}
}

func taskTraceUniquePositions(blocks []string) map[string]int {
	positions := make(map[string]int, len(blocks))
	for i, block := range blocks {
		if _, ok := positions[block]; ok {
			positions[block] = -1
		} else {
			positions[block] = i
		}
	}
	return positions
}

// An unchanged paragraph inside a revision can separate several edits.
// Only align blocks that occur once on both sides and keep their order
// relative to every other unique match. Repeated and moved blocks never
// justify discarding another writer's text. Avoid a quadratic diff table.
func taskTraceSplitBlockChanges(changes []taskTraceDiscussionChange, base, blocks []string, writer int) []taskTraceDiscussionChange {
	whole := taskTraceBlockChange(base, blocks, 0, writer)
	if whole.start == whole.end && len(whole.replacement) == 0 {
		return changes
	}
	original, edited := base[whole.start:whole.end], whole.replacement
	if len(original) < 2 || len(edited) < 2 {
		return append(changes, whole)
	}
	left, right := taskTraceUniquePositions(original), taskTraceUniquePositions(edited)
	type match struct{ old, next, rightMin int }
	var matches []match
	for i, block := range original {
		if j, ok := right[block]; ok && left[block] == i && j >= 0 {
			matches = append(matches, match{old: i, next: j})
		}
	}
	limit := len(edited)
	for i := len(matches) - 1; i >= 0; i-- {
		matches[i].rightMin = limit
		limit = min(limit, matches[i].next)
	}
	a, b := 0, 0
	appendGap := func(end, tail int) {
		if end == a && tail == b {
			return
		}
		part := taskTraceBlockChange(original[a:end], edited[b:tail], whole.start+a, writer)
		if part.start != part.end || len(part.replacement) != 0 {
			changes = append(changes, part)
		}
	}
	highest := -1
	for _, point := range matches {
		if point.next > highest && point.next < point.rightMin {
			appendGap(point.old, point.next)
			a, b = point.old+1, point.next+1
		}
		highest = max(highest, point.next)
	}
	appendGap(len(original), len(edited))
	return changes
}

// Adjacent paragraphs can be one writer's single replacement but overlap
// another writer's edit in just one paragraph. Split at actual edit boundaries
// so untouched neighbors cannot be restored. Keep equal ranges together.
func taskTraceAlignParagraphRuns(base []string, branches [][]string, changes []taskTraceDiscussionChange) []taskTraceDiscussionChange {
	if len(changes) < 2 || !slices.ContainsFunc(changes, func(c taskTraceDiscussionChange) bool { return c.end-c.start > 1 }) {
		return changes
	}
	cuts := make([]bool, len(base)+1)
	for _, edit := range changes {
		cuts[edit.start], cuts[edit.end] = true, true
	}
	original := taskTraceUniquePositions(base)
	positions := make([]map[string]int, len(branches))
	var aligned []taskTraceDiscussionChange
	for _, edit := range changes {
		if positions[edit.writer] == nil {
			positions[edit.writer] = taskTraceUniquePositions(branches[edit.writer])
		}
		if !edit.alignable(base, original, positions[edit.writer]) {
			aligned = append(aligned, edit)
			continue
		}
		start := edit.start
		for i := start + 1; i <= edit.end; i++ {
			if cuts[i] {
				part := taskTraceDiscussionChange{start: start, end: i, writer: edit.writer}
				if len(edit.replacement) > 0 {
					part.replacement = edit.replacement[start-edit.start : i-edit.start]
				}
				aligned = append(aligned, part)
				start = i
			}
		}
	}
	return aligned
}

// Never assign positions to moved or repeated blocks, tables, or replacements
// of an unknown width. An unambiguous deletion can be split like a replacement.
func (change taskTraceDiscussionChange) alignable(base []string, original, edited map[string]int) bool {
	width := change.end - change.start
	if width < 2 || (len(change.replacement) != 0 && len(change.replacement) != width) {
		return false
	}
	paragraph := func(s string) bool {
		return (strings.HasPrefix(s, "<p>") || strings.HasPrefix(s, "<p ")) && strings.HasSuffix(s, "</p>")
	}
	for i, block := range base[change.start:change.end] {
		if _, moved := edited[block]; moved || original[block] < 0 || !paragraph(block) {
			return false
		}
		if len(change.replacement) != 0 {
			next := change.replacement[i]
			if _, moved := original[next]; moved || edited[next] < 0 || !paragraph(next) {
				return false
			}
		}
	}
	return true
}

type taskTraceImageParagraph struct {
	open, before, text, after string
}

// Only a single nonblank text node surrounded by images has unambiguous
// anchors. Preserve the complete original tokens, including escaped text.
func taskTraceReadImageParagraph(block string) (taskTraceImageParagraph, bool) {
	var p taskTraceImageParagraph
	z := html.NewTokenizer(strings.NewReader(block))
	if z.Next() != html.StartTagToken {
		return p, false
	}
	p.open = string(z.Raw())
	if z.Token().Data != "p" {
		return p, false
	}
	var before, after strings.Builder
	for {
		switch z.Next() {
		case html.TextToken:
			if p.text != "" {
				return p, false
			}
			p.text = string(z.Raw())
			if strings.TrimSpace(string(z.Text())) == "" {
				return p, false
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			raw := string(z.Raw())
			if z.Token().Data != "img" {
				return p, false
			}
			if p.text == "" {
				before.WriteString(raw)
			} else {
				after.WriteString(raw)
			}
		case html.EndTagToken:
			p.before, p.after = before.String(), after.String()
			return p, p.text != "" && z.Token().Data == "p" && z.Next() == html.ErrorToken
		case html.ErrorToken, html.CommentToken, html.DoctypeToken:
			return p, false
		}
	}
}

// Two contributors may paste different images at the edges of a paragraph
// while a third corrects its text. Retain all three changes without copying
// obsolete words around each image. Conflicting text remains alternatives.
func taskTraceMergeEdgeImages(original string, choices [][]string) string {
	if !slices.ContainsFunc(choices, func(c []string) bool { return len(c) == 1 && strings.Contains(c[0], "<img") }) {
		return ""
	}
	base, ok := taskTraceReadImageParagraph(original)
	if !ok || base.before != "" || base.after != "" {
		return ""
	}
	var before, after strings.Builder
	text := base.text
	for _, option := range choices {
		if len(option) != 1 {
			return ""
		}
		part, ok := taskTraceReadImageParagraph(option[0])
		if !ok || part.open != base.open {
			return ""
		}
		if part.text != base.text {
			if text != base.text && text != part.text {
				return ""
			}
			text = part.text
		}
		before.WriteString(part.before)
		after.WriteString(part.after)
	}
	return base.open + before.String() + text + after.String() + "</p>"
}

// Align only simple paragraphs with the same line and image boundaries.
// Even slots hold an uninterrupted run of images, odd slots hold text or
// a hard break. Empty edge slots allow adding/removing an image without
// treating the adjacent caption as a competing edit.
func taskTraceInlineSlots(block string, imagePositions map[string]int) (open string, slots []string) {
	z := html.NewTokenizer(strings.NewReader(block))
	if z.Next() != html.StartTagToken {
		return "", nil
	}
	open = string(z.Raw())
	if z.Token().Data != "p" {
		return "", nil
	}
	var images strings.Builder
	lineStart := true
	for {
		switch z.Next() {
		case html.TextToken:
			slots = append(slots, images.String(), string(z.Raw()))
			images.Reset()
			lineStart = false
		case html.StartTagToken, html.SelfClosingTagToken:
			raw := string(z.Raw())
			tag := z.Token()
			switch {
			case tag.Data == "img":
				key := taskTraceInlineImageKey(tag)
				if pos, ok := imagePositions[key]; key == "" || (ok && pos != len(slots)) {
					return "", nil
				}
				imagePositions[key] = len(slots)
				images.WriteString(raw)
			case tag.Data == "br" && len(tag.Attr) == 0:
				if lineStart {
					slots = append(slots, images.String(), "")
					images.Reset()
				}
				slots = append(slots, images.String(), raw)
				images.Reset()
				lineStart = true
			default:
				return "", nil
			}
		case html.EndTagToken:
			if z.Token().Data != "p" || z.Next() != html.ErrorToken {
				return "", nil
			}
			if lineStart {
				slots = append(slots, images.String(), "")
				images.Reset()
			}
			return open, append(slots, images.String())
		case html.ErrorToken, html.CommentToken, html.DoctypeToken:
			return "", nil
		}
	}
}

func taskTraceInlineImageKey(tag html.Token) string {
	for _, name := range []string{"data-tasktrace-src", "data-src", "src"} {
		for _, attr := range tag.Attr {
			if attr.Key == name && attr.Val != "" {
				if match := taskTraceMarkdownImage.FindStringSubmatch(attr.Val); len(match) == 3 {
					return match[1] + ":" + match[2]
				}
				return attr.Val
			}
		}
	}
	return ""
}

func taskTraceMergeInlineSlots(original string, choices [][]string) string {
	if !strings.Contains(original, "<br") && !strings.Contains(original, "<img") {
		return ""
	}
	imagePositions := map[string]int{}
	open, base := taskTraceInlineSlots(original, imagePositions)
	if base == nil {
		return ""
	}
	merged := slices.Clone(base)
	positions := taskTraceUniquePositions(base)
	for _, option := range choices {
		if len(option) != 1 {
			return ""
		}
		tag, next := taskTraceInlineSlots(option[0], imagePositions)
		if tag != open || len(next) != len(base) {
			return ""
		}
		for i, value := range next {
			if value == base[i] || value == merged[i] {
				continue
			}
			if strings.HasPrefix(value, "<br") || strings.HasPrefix(base[i], "<br") {
				return ""
			}
			// A move or two different edits at the same position have
			// no safe winner. Retain both complete alternatives.
			if _, moved := positions[value]; (value != "" && moved) || merged[i] != base[i] {
				return ""
			}
			merged[i] = value
		}
	}
	for _, value := range merged {
		if !strings.HasPrefix(value, "<br") && strings.TrimSpace(html.UnescapeString(value)) != "" {
			return open + strings.Join(merged, "") + "</p>"
		}
	}
	return ""
}

// A wide replacement may overlap multiple distinct edits by the same
// person. Reconstruct one alternative per writer, in stable revision order.
func taskTraceCompetingBlocks(base []string, group []taskTraceDiscussionChange, start, end int) string {
	sort.SliceStable(group, func(i, j int) bool { return group[i].writer < group[j].writer })
	seen := map[string]bool{}
	choices := make([][]string, 0)
	for len(group) > 0 {
		writer, cursor := group[0].writer, start
		var choice []string
		for len(group) > 0 && group[0].writer == writer {
			edit := group[0]
			choice = append(choice, base[cursor:edit.start]...)
			choice = append(choice, edit.replacement...)
			cursor, group = edit.end, group[1:]
		}
		choice = append(choice, base[cursor:end]...)
		key := strings.Join(choice, "")
		if !seen[key] {
			choices = append(choices, choice)
			seen[key] = true
		}
	}
	if end == start+1 {
		if merged := taskTraceMergeEdgeImages(base[start], choices); merged != "" {
			return merged
		}
		if merged := taskTraceMergeInlineSlots(base[start], choices); merged != "" {
			return merged
		}
		if merged := taskTraceMergeSoftLines(base[start], choices); merged != "" {
			return merged
		}
	}
	return taskTraceMarkdownMergeBlocks(choices, true)
}

func taskTraceCombineDiscussion(original string, bodies []string) string {
	if len(bodies) == 1 {
		return bodies[0]
	}
	base, _ := taskTraceDiscussionBlocks(original)
	var alternatives [][]string
	for _, body := range bodies {
		blocks, ok := taskTraceDiscussionBlocks(body)
		if !ok {
			return strings.Join(bodies, "<br>")
		}
		alternatives = append(alternatives, blocks)
	}
	return taskTraceMergeEditedBlocks(base, alternatives)
}

// Only competing edits to the same range require multiple alternatives.
// Project each writer's change onto the common body once. Otherwise a third
// writer editing a different paragraph would put both obsolete versions back.
func taskTraceMergeEditedBlocks(base []string, alternatives [][]string) string {
	if len(base) == 0 || len(alternatives) < 2 {
		return taskTraceMarkdownMergeBlocks(alternatives, true)
	}
	var changes []taskTraceDiscussionChange
	for i, blocks := range alternatives {
		changes = taskTraceSplitBlockChanges(changes, base, blocks, i)
	}
	changes = taskTraceAlignDiscussionInsertions(base, changes)
	changes = taskTraceAlignParagraphRuns(base, alternatives, changes)
	sort.SliceStable(changes, func(i, j int) bool {
		if changes[i].start == changes[j].start {
			return changes[i].end < changes[j].end
		}
		return changes[i].start < changes[j].start
	})
	var result strings.Builder
	cursor := 0
	for len(changes) != 0 {
		first := changes[0]
		end, n := first.end, 1
		// Insertions at the same boundary form a group of their own.
		for n < len(changes) && (changes[n].start < end ||
			(first.start == end && changes[n].start == end && changes[n].end == end)) {
			end = max(end, changes[n].end)
			n++
		}
		result.WriteString(strings.Join(base[cursor:first.start], ""))
		if n == 1 {
			result.WriteString(strings.Join(first.replacement, ""))
		} else {
			result.WriteString(taskTraceCompetingBlocks(base, changes[:n], first.start, end))
		}
		cursor = end
		changes = changes[n:]
	}
	result.WriteString(strings.Join(base[cursor:], ""))
	if result.Len() == 0 {
		// Complementary removals must not leave only an invisible marker.
		return taskTraceMarkdownMergeBlocks(alternatives, true)
	}
	return result.String()
}

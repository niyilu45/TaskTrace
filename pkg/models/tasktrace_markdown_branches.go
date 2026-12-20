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

// An editor may have read a composite of several revisions. Reconstruct
// exactly those visible layers, including a newer subgroup and an older
// offline participant. Only actual versions provide text. The shared limits
// also bound malformed/cyclic histories and repeated subgroup expansion.
type taskTraceDailyMerge struct {
	index     taskTraceRevisionIndex
	body      func(string) string
	groups    int
	exhausted bool
}

func (merge *taskTraceDailyMerge) base(ids []string, depth int) string {
	if depth > 32 || merge.groups >= 256 || merge.exhausted {
		merge.exhausted = true
		return ""
	}
	merge.groups++
	parents, valid := merge.index.nearest(ids)
	if !valid {
		merge.exhausted = true
		return ""
	}
	if len(parents) == 0 {
		return ""
	}
	for _, parent := range parents {
		if parent == taskTraceEmptyDayOrigin || merge.index[parent].row == nil || slices.Contains(ids, parent) {
			return ""
		}
	}
	if len(parents) == 1 {
		return merge.body(parents[0])
	}
	// Two unrelated legacy rows are not evidence of a combined version.
	// A lost older parent can still leave a complete visible group.
	connected := merge.index.branches(slices.Clone(parents))
	if len(connected) != len(parents) {
		return ""
	}
	return merge.render(connected, depth+1)
}

func (merge *taskTraceDailyMerge) render(ids []string, depth int) string {
	base := merge.base(ids, depth)
	parts := merge.bodies(ids, depth)
	if merge.exhausted {
		if depth > 0 {
			return ""
		}
		base = ""
		parts = make([]string, 0, len(ids))
		for _, id := range ids {
			parts = append(parts, merge.body(id))
		}
	}
	return taskTraceMarkdownBranchBody(base, parts)
}

// Two writers may have seen the same newer revision, then saved a
// different number of times before an offline device reconnects. Group by
// the first ancestors shared by a subset of the writers. A revision seen
// by just one writer (e.g. the other half of a review) cannot establish a
// subgroup and must not separate that writer from a shared earlier edit.
func (merge *taskTraceDailyMerge) forkGroups(ids []string) (map[string][]string, string) {
	history := make(map[string]map[string]bool, len(ids))
	counts := make(map[string]int)
	for _, id := range ids {
		history[id] = merge.index.ancestors(merge.index[id])
		for parent := range history[id] {
			counts[parent]++
		}
	}
	keys := make(map[string]string, len(ids))
	groups := make(map[string][]string)
	for _, id := range ids {
		var forks []string
		for parent := range history[id] {
			if counts[parent] < 2 || counts[parent] == len(ids) {
				continue
			}
			if !slices.ContainsFunc(merge.index[parent].parents, func(earlier string) bool {
				return history[id][earlier] && counts[earlier] < len(ids)
			}) {
				forks = append(forks, parent)
			}
		}
		if len(forks) == 0 {
			continue
		}
		slices.Sort(forks)
		key := strings.Join(forks, ",")
		if keys[key] == "" {
			keys[key] = id
		}
		first := keys[key]
		groups[first] = append(groups[first], id)
	}
	return groups, taskTraceDailyReviewHub(groups, history, counts, len(ids))
}

// Multiple reviewers can share the same two drafts. Use a representative
// only if every cross-group revision was seen by exactly two entire groups.
// Histories private to one group are handled by its recursive merge.
func taskTraceDailyReviewHub(groups map[string][]string, history map[string]map[string]bool, counts map[string]int, total int) string {
	if len(groups) < 3 {
		return ""
	}
	first := make(map[string]string)
	links := make(map[string]int)
	required := 0
	for leader, members := range groups {
		seen := make(map[string]bool)
		for _, id := range members {
			for parent := range history[id] {
				if counts[parent] < 2 || counts[parent] == total || seen[parent] {
					continue
				}
				seen[parent] = true
				other, ok := first[parent]
				if !ok {
					first[parent] = leader
					continue
				}
				if other == "" || counts[parent] != len(members)+len(groups[other]) {
					return ""
				}
				first[parent] = ""
				links[leader]++
				links[other]++
				required++
			}
		}
	}
	if len(links) == len(groups) {
		for leader, count := range links {
			if count == required {
				return leader
			}
		}
	}
	return ""
}

func taskTraceDailyHasBasis(body string) bool {
	blocks, complete, ok := taskTraceProgressBlocks(body, nil, nil)
	return ok && complete && len(blocks) > 0
}

// The reviewer saw both L and R. Other writers started from L or R alone.
// Compare each with the unmodified review, then combine the contributions
// against that review so one side's changes cannot affect the next diff.
func (merge *taskTraceDailyMerge) crossedReview(ids, parts []string, groups map[string][]string, hub string, depth int) []string {
	position := slices.Index(ids, hub)
	if position < 0 || !taskTraceDailyHasBasis(parts[position]) {
		return nil
	}
	review := parts[position]
	var bodies, alternatives []string
	slot := -1
	for i, id := range ids {
		if groups[id] == nil {
			bodies = append(bodies, parts[i])
			continue
		}
		if slot < 0 {
			slot = len(bodies)
			bodies = append(bodies, "")
		}
		if i == position {
			continue
		}
		base := merge.base([]string{hub, id}, depth+1)
		if !taskTraceDailyHasBasis(base) {
			return nil
		}
		pair := []string{parts[i], review}
		if i > position {
			slices.Reverse(pair)
		}
		alternatives = append(alternatives, taskTraceMarkdownBranchBody(base, pair))
	}
	if len(alternatives) < 2 {
		return nil
	}
	bodies[slot] = taskTraceMarkdownBranchBody(review, alternatives)
	return bodies
}

// Collapse display content only. Preserve all actual revision IDs, authors
// and digests for subsequent saves, even in nested offline groups.
func (merge *taskTraceDailyMerge) bodies(ids []string, depth int) []string {
	if merge.exhausted {
		return nil
	}
	var groups map[string][]string
	var hub string
	if len(ids) >= 3 {
		groups, hub = merge.forkGroups(ids)
	}
	var active []string
	bodies := make([]string, 0, len(ids))
	for _, id := range ids {
		peers, grouped := groups[id]
		if grouped && peers == nil {
			continue // already included in a preceding group's body
		}
		if hub != "" {
			active = append(active, id)
		}
		if len(peers) > 1 && len(peers) < len(ids) {
			if base := merge.base(peers, depth+1); base != "" {
				parts := merge.bodies(peers, depth+1)
				if merge.exhausted {
					return nil
				}
				bodies = append(bodies, taskTraceMarkdownBranchBody(base, parts))
				for _, peer := range peers[1:] {
					groups[peer] = nil
				}
				continue
			}
			if merge.exhausted {
				return nil
			}
			hub = "" // missing group baseline: retain the alternatives
		}
		bodies = append(bodies, merge.body(id))
	}
	if hub != "" {
		if crossed := merge.crossedReview(active, bodies, groups, hub, depth); crossed != nil {
			return crossed
		}
	}
	return bodies
}

// A common ancestor contributes only the comparison text. Never restore
// a reference that is absent from every live revision.
func taskTraceProgressBlocks(raw string, references *strings.Builder, seen map[string]bool) ([]string, bool, bool) {
	body := taskTraceTeamMarker.ReplaceAllString(raw, "")
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return nil, false, false
	}
	var container *html.Node
	taskTraceWalk(doc, func(node *html.Node) {
		if node.Type == html.ElementNode && node.Data == "body" {
			container = node
		}
	})
	if container == nil {
		return nil, false, false
	}
	var group []string
	onlyBlocks := true
	for node := container.FirstChild; node != nil; node = node.NextSibling {
		if node.Type == html.ElementNode && node.Data == "blockquote" && taskTraceAttribute(node, "data-tasktrace-reference") == "1" {
			id := taskTraceAttribute(node, "data-reference-id")
			if id != "" {
				if references != nil && !seen[id] {
					seen[id] = true
					_ = html.Render(references, node)
				}
				continue
			}
		}
		// Ignore layout whitespace between paragraphs, but preserve spaces
		// between inline elements, preformatted text and explicit empty rows.
		if node.Type == html.TextNode && strings.Trim(node.Data, " \t\r\n\f") == "" &&
			node.PrevSibling != nil && node.PrevSibling.Data == "p" && node.NextSibling != nil && node.NextSibling.Data == "p" {
			continue
		}
		onlyBlocks = onlyBlocks && node.Type == html.ElementNode
		var block strings.Builder
		_ = html.Render(&block, node)
		group = append(group, block.String())
	}
	return group, onlyBlocks, true
}

// Render live revisions in the same order as the daily editor. Only reparse
// the small set of concurrent bodies, not each version in a task's history.
func taskTraceMarkdownBranchBody(original string, bodies []string) string {
	if len(bodies) == 0 {
		return ""
	}
	var blocks [][]string
	var references strings.Builder
	seenReference := map[string]bool{}
	seenBody := map[string]bool{}
	onlyBlocks := true
	for _, raw := range bodies {
		group, complete, ok := taskTraceProgressBlocks(raw, &references, seenReference)
		if !ok {
			return strings.Join(bodies, "")
		}
		onlyBlocks = onlyBlocks && complete
		if key := strings.Join(group, ""); !seenBody[key] {
			seenBody[key] = true
			blocks = append(blocks, group)
		}
	}
	var merged string
	if onlyBlocks && original != "" && len(blocks) > 1 {
		if base, complete, ok := taskTraceProgressBlocks(original, nil, nil); complete && ok {
			merged = taskTraceMergeEditedBlocks(base, blocks)
		}
	}
	if merged == "" {
		merged = taskTraceMarkdownMergeBlocks(blocks, onlyBlocks)
	}
	return taskTraceMarkdownDistinctImages(merged) + references.String()
}

func taskTraceMarkdownMergeBlocks(blocks [][]string, onlyBlocks bool) string {
	first := blocks[0]
	prefix, suffix := len(first), len(first)
	for _, group := range blocks[1:] {
		if !onlyBlocks {
			prefix, suffix = 0, 0
			break
		}
		start := 0
		for start < prefix && start < len(group) && first[start] == group[start] {
			start++
		}
		end := 0
		for end < suffix && end < len(group) && first[len(first)-1-end] == group[len(group)-1-end] {
			end++
		}
		prefix, suffix = start, end
	}
	for _, group := range blocks {
		suffix = min(suffix, len(group)-prefix)
	}
	var result strings.Builder
	result.WriteString(strings.Join(first[:prefix], ""))
	for _, group := range blocks {
		result.WriteString(strings.Join(group[prefix:len(group)-suffix], ""))
	}
	result.WriteString(strings.Join(first[len(first)-suffix:], ""))
	return result.String()
}

// Deduplicate only the author's own attachments. Quoted snapshots keep
// their own images, even if the same picture also appears in the edit.
func taskTraceMarkdownDistinctImages(body string) string {
	if !strings.Contains(body, "<img") {
		return body
	}
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return body
	}
	seen := map[string]bool{}
	var duplicates []*html.Node
	taskTraceWalk(doc, func(node *html.Node) {
		if node.Type != html.ElementNode || node.Data != "img" {
			return
		}
		key := taskTraceAttribute(node, "data-src")
		if key == "" {
			key = taskTraceAttribute(node, "src")
		}
		if key == "" {
			return
		}
		if match := taskTraceMarkdownImage.FindStringSubmatch(key); len(match) == 3 {
			key = match[1] + ":" + match[2]
		}
		if seen[key] {
			duplicates = append(duplicates, node)
		}
		seen[key] = true
	})
	for _, node := range duplicates {
		node.Parent.RemoveChild(node)
	}
	return taskTraceTeamRenderDocument(doc)
}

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
	"errors"
	"html"
	"slices"
	"strconv"
	"strings"
)

// Keep original markup on the server. Only text at the same position in
// every option is selectable. In particular a shifted paragraph is not a
// pair of independent replacements.
type taskTraceReviewLine struct {
	prefix, body, suffix string
}

func taskTraceReviewRows(value string) []taskTraceReviewLine {
	blocks, ok := taskTraceDiscussionBlocks(value)
	if !ok || strings.Join(blocks, "") != value {
		return nil
	}
	var rows []taskTraceReviewLine
	for _, block := range blocks {
		if (!strings.HasPrefix(block, "<p>") && !strings.HasPrefix(block, "<p ")) || !strings.HasSuffix(block, "</p>") {
			return nil
		}
		open, body, _ := strings.Cut(strings.TrimSuffix(block, "</p>"), ">")
		split := strings.Contains(body, "<br/>")
		prefix := open + ">"
		for line := range strings.SplitSeq(body, "<br/>") {
			if strings.Contains(line, "<br") || (split && strings.Contains(line, "<") && taskTraceNoteSlots("<p>"+line+"</p>") == nil) {
				return nil
			}
			rows = append(rows, taskTraceReviewLine{prefix: prefix, body: line})
			prefix = "<br/>"
		}
		rows[len(rows)-1].suffix = "</p>"
	}
	return rows
}

type taskTraceLineReview struct {
	rows    [][]taskTraceReviewLine
	numbers []int
}

func taskTraceReviewLines(values []string) taskTraceLineReview {
	var review taskTraceLineReview
	if len(values) < 2 {
		return review
	}
	for _, value := range values {
		lines := taskTraceReviewRows(value)
		if len(lines) == 0 || (len(review.rows) > 0 && len(lines) != len(review.rows[0])) {
			return taskTraceLineReview{}
		}
		review.rows = append(review.rows, lines)
	}
	positions := make(map[string]int)
	for i, base := range review.rows[0] {
		changed := false
		for _, version := range review.rows {
			row := version[i]
			if row.prefix != base.prefix || row.suffix != base.suffix {
				return taskTraceLineReview{}
			}
			changed = changed || row.body != base.body
			key := strings.TrimSpace(html.UnescapeString(row.body))
			if key != "" {
				if n, exists := positions[key]; exists && n != i {
					return taskTraceLineReview{}
				}
				positions[key] = i
			}
		}
		if !changed {
			continue
		}
		for _, version := range review.rows {
			body := version[i].body
			if strings.Contains(body, "<") || strings.TrimSpace(html.UnescapeString(body)) == "" {
				return taskTraceLineReview{}
			}
		}
		review.numbers = append(review.numbers, i+1)
	}
	if len(review.numbers) < 2 {
		return taskTraceLineReview{}
	}
	return review
}

func (conflict TaskTraceTeamConflict) lineReview(versions []teamItemParts) taskTraceLineReview {
	var values []string
	if conflict.Field == "description" {
		values = append(values, conflict.Base)
		for _, option := range conflict.Options {
			values = append(values, option.Value)
		}
	} else {
		for _, version := range versions {
			values = append(values, version.fields[itemNote])
		}
	}
	return taskTraceReviewLines(values)
}

func (choice TaskTraceTeamResolution) hasLineChoices() bool {
	for key := range choice.ItemChoices {
		if strings.Contains(key, ":") {
			return true
		}
	}
	return false
}

func (review taskTraceLineReview) render(indices []int) string {
	var out strings.Builder
	next := 0
	for i, row := range review.rows[0] {
		if next < len(review.numbers) && review.numbers[next] == i+1 {
			row = review.rows[indices[next]][i]
			next++
		}
		out.WriteString(row.prefix)
		out.WriteString(row.body)
		out.WriteString(row.suffix)
	}
	return out.String()
}

func (conflict TaskTraceTeamConflict) resolveLines(choice TaskTraceTeamResolution) (string, error) {
	names, versions := conflict.itemDifferences()
	review := conflict.lineReview(versions)
	prefix := "description:"
	if len(versions) > 0 {
		prefix = "note:"
		names = slices.DeleteFunc(names, func(name string) bool { return name == "note" })
	}
	if choice.Value != "" || len(review.numbers) == 0 || len(choice.ItemChoices) != len(names)+len(review.numbers) {
		return "", errors.New("invalid disputed line selections")
	}
	indices := make([]int, len(review.numbers))
	for i, n := range review.numbers {
		index, ok := choice.ItemChoices[prefix+strconv.Itoa(n)]
		if !ok || index < 0 || index >= len(review.rows) {
			return "", errors.New("missing or invalid disputed line")
		}
		indices[i] = index
	}
	text := review.render(indices)
	if len(versions) == 0 {
		return text, nil
	}
	merged, err := choice.selectItemFields(names, versions)
	if err != nil {
		return "", err
	}
	merged.fields[itemNote] = text
	return merged.render(), nil
}

// A prefix/suffix can change between a paragraph boundary and a soft
// break when an independent line is inserted at either edge. Match the
// surrounding paragraph instead, including its attributes and whether
// consecutive disputed lines still belong to the same paragraph.
func (review taskTraceLineReview) disputedParagraphs() []string {
	layout := make([]string, 0, len(review.numbers))
	start := 0
	for _, n := range review.numbers {
		open := ""
		for _, row := range review.rows[0][start:n] {
			if row.prefix != "<br/>" {
				open = row.prefix
			}
		}
		layout = append(layout, open)
		start = n
	}
	return layout
}

// A mixed decision need not equal any single option. After checking that
// independent edits replay both ways, pin the ordered alternatives for each
// disputed line and use the current version for everything else.
func taskTraceReapplyLines(before, after []string, selected string) (string, bool) {
	old, fresh := taskTraceReviewLines(before), taskTraceReviewLines(after)
	if len(old.numbers) == 0 || len(old.numbers) != len(fresh.numbers) || len(before) != len(after) {
		return "", false
	}
	if !slices.Equal(old.disputedParagraphs(), fresh.disputedParagraphs()) {
		return "", false
	}
	chosen := taskTraceReviewRows(selected)
	if len(chosen) != len(old.rows[0]) {
		return "", false
	}
	indices := make([]int, len(old.numbers))
	for i, n := range old.numbers {
		for j, version := range old.rows {
			if version[n-1].body != fresh.rows[j][fresh.numbers[i]-1].body {
				return "", false
			}
			if version[n-1] == chosen[n-1] {
				indices[i] = j
			}
		}
	}
	if old.render(indices) != selected {
		return "", false
	}
	return fresh.render(indices), true
}

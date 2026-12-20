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

// The floating editor stores several lines in a single paragraph. Compare
// complete lines instead of appending two copies when one writer added a
// break. Only one common original can establish the position of each edit.
func taskTracePlanSoftLines(shared string, changes []taskTraceParagraphEdit) (taskTraceParagraphPlan, bool) {
	if len(changes) == 0 {
		return taskTraceParagraphPlan{}, false
	}
	original := changes[0].before
	choices := [][]string{{shared}}
	for _, edit := range changes {
		if edit.before != original {
			return taskTraceParagraphPlan{}, false
		}
		choices = append(choices, []string{edit.after})
	}
	merged := taskTraceMergeSoftLines(original, choices)
	return taskTraceParagraphPlan{base: merged}, merged != ""
}

func taskTraceMergeSoftLines(original string, choices [][]string) string {
	const br, boundary = "<br/>", "</p><p>"
	if !strings.Contains(original, br) && !slices.ContainsFunc(choices, func(c []string) bool {
		return len(c) == 1 && strings.Contains(c[0], br)
	}) {
		return ""
	}
	layout := taskTraceParagraphLayout{positions: map[string]int{}, aligned: map[string][]string{}}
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
	base := align(original)
	if base == nil {
		return ""
	}
	merged := slices.Clone(base)
	for _, choice := range choices {
		if len(choice) != 1 {
			return ""
		}
		lines := align(choice[0])
		if lines == nil {
			return ""
		}
		for i, line := range lines {
			if line == base[i] || line == merged[i] {
				continue
			}
			if merged[i] != base[i] {
				return ""
			}
			merged[i] = line
		}
	}
	result := strings.Join(merged, "")
	text := strings.ReplaceAll(result, boundary, "")
	if len(text) <= len("<p></p>") || strings.TrimSpace(html.UnescapeString(text[len("<p>"):len(text)-len("</p>")])) == "" {
		return ""
	}
	return opening + strings.ReplaceAll(result[len("<p>"):], boundary, br)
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

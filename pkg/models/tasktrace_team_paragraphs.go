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

// A description or a note uses explicit conflict choices. Only combine
// updates to distinct paragraphs with known baselines. Do not guess how to
// align repeated/moved blocks, insertions, deletions, or complex documents.
func taskTraceMergeParagraphs(shared string, changes []taskTraceParagraphEdit) (string, bool) {
	if len(changes) == 0 || strings.Count(shared, "</p>") < 2 {
		return "", false
	}
	positions := map[string]int{}
	parse := func(body string) []string {
		if strings.Contains(body, "/attachments/") {
			return nil
		}
		blocks, ok := taskTraceDiscussionBlocks(body)
		if !ok || strings.Join(blocks, "") != body {
			return nil
		}
		for i, block := range blocks {
			if !strings.HasPrefix(block, "<p>") && !strings.HasPrefix(block, "<p ") {
				return nil
			}
			if index, known := positions[block]; known && index != i {
				return nil
			}
			positions[block] = i
		}
		return blocks
	}
	current := parse(shared)
	if len(current) < 2 {
		return "", false
	}
	merged := slices.Clone(current)
	proposed := make([]bool, len(current))
	for _, change := range changes {
		before, after := parse(change.before), parse(change.after)
		if len(before) != len(current) || len(after) != len(current) {
			return "", false
		}
		for i, value := range after {
			if value == before[i] {
				continue
			}
			// Compare against the immutable shared snapshot and also
			// against the other proposals, independently of their order.
			if current[i] != before[i] && current[i] != value ||
				proposed[i] && merged[i] != value {
				return "", false
			}
			merged[i], proposed[i] = value, true
		}
	}
	return strings.Join(merged, ""), true
}

func taskTraceParagraphDeltaAccepted(before, after, accepted string) bool {
	if before == after || !strings.Contains(accepted, "</p>") {
		return false
	}
	value, ok := taskTraceMergeParagraphs(accepted, []taskTraceParagraphEdit{{before, after}})
	return ok && value == accepted
}

// Record paragraph subsets only for the permission-filtered participants
// in the current decision. An old snapshot must not re-apply a paragraph
// after a later edit, or acknowledge a different pending field.
func taskTraceRememberParagraphDeltas(manifest *TaskTraceTeamManifest, snapshots []TaskTraceTeamSnapshot, node, field, required, accepted string) bool {
	if (field != "description" && !strings.HasPrefix(field, "outstanding:")) || strings.Count(accepted, "</p>") < 2 {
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

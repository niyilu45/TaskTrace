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
	"slices"
	"strings"
)

// These indices match teamItemParts. A reminder and its recurrence are one
// schedule. The completion timestamp always travels with the completed flag.
var taskTraceItemChoiceNames = [itemFields]string{"content", "note", "done", "completion", "reminder"}

// Keep whole-row choices for additions, deletions and single-field disputes.
// For multiple disputes the user can keep a title from one writer and a note
// from another without losing an already merged progress or reminder change.
func (conflict TaskTraceTeamConflict) itemChoices() ([]string, []teamItemParts) {
	names, versions := conflict.itemDifferences()
	if len(names) < 2 {
		return nil, nil
	}
	return names, versions
}

func (conflict TaskTraceTeamConflict) itemDifferences() ([]string, []teamItemParts) {
	if !strings.HasPrefix(conflict.Field, "outstanding:") || conflict.Base == "" || len(conflict.Options) == 0 {
		return nil, nil
	}
	versions := make([]teamItemParts, 1, len(conflict.Options)+1)
	versions[0] = parseTeamItemParts(conflict.Base)
	var different [itemFields]bool
	for _, option := range conflict.Options {
		if option.Value == "" {
			return nil, nil
		}
		version := parseTeamItemParts(option.Value)
		versions = append(versions, version)
		for i, value := range version.fields {
			if value != versions[0].fields[i] {
				different[i] = true
			}
		}
	}
	var names []string
	for i, changed := range different {
		if changed {
			names = append(names, taskTraceItemChoiceNames[i])
		}
	}
	return names, versions
}

// Never accept reconstructed HTML, preview URLs or unreviewed fields from
// the browser. A choice is an index in this exact stored conflict, with zero
// selecting its base. Ordinary value-only requests remain wire compatible.
func (conflict TaskTraceTeamConflict) resolveValue(choice TaskTraceTeamResolution) (string, error) {
	if choice.ItemChoices == nil {
		if choice.Value == conflict.Base {
			return choice.Value, nil
		}
		for _, option := range conflict.Options {
			if choice.Value == option.Value {
				return choice.Value, nil
			}
		}
		return "", errors.New("invalid conflict resolution")
	}
	if choice.hasLineChoices() {
		return conflict.resolveLines(choice)
	}
	names, versions := conflict.itemChoices()
	if len(names) == 0 || choice.Value != "" || len(names) != len(choice.ItemChoices) {
		return "", errors.New("invalid outstanding item selections")
	}
	merged, err := choice.selectItemFields(names, versions)
	if err != nil {
		return "", err
	}
	return merged.render(), nil
}

func (choice TaskTraceTeamResolution) selectItemFields(names []string, versions []teamItemParts) (teamItemParts, error) {
	merged := versions[0]
	for _, name := range names {
		index, ok := choice.ItemChoices[name]
		if !ok || index < 0 || index >= len(versions) {
			return teamItemParts{}, errors.New("missing or invalid outstanding item selection")
		}
		for part, label := range taskTraceItemChoiceNames {
			if label == name {
				merged.copyField(part, versions[index])
				break
			}
		}
	}
	return merged, nil
}

// Compare the choices the reviewer actually saw, rather than just the
// fingerprint of a whole item. A fresh completion percentage can change
// every row without changing the disputed title or note. Recompute using
// the current authorized snapshots while still holding the share lock.
func (record *taskTraceTeamResolutionRecord) refreshReviewedDecision(binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, original []TaskTraceTeamConflict, current []TaskTraceTeamSnapshot, local TaskTraceTeamSnapshot, base, required string, sameVersions bool) bool {
	if record.Field != "description" && !strings.HasPrefix(record.Field, "outstanding:") {
		return false
	}
	for _, reviewed := range original {
		if reviewed.NodeID != record.NodeID || reviewed.Field != record.Field {
			continue
		}
		task, exists := taskTraceTeamTaskMap(local)[record.NodeID]
		if !exists {
			return false
		}
		merged, options, conflict := taskTraceTeamFindMergeField(current, manifest, record.NodeID, record.Field, base, required, task)
		if !conflict {
			return false
		}
		if sameVersions && reviewed.Base == merged && slices.EqualFunc(reviewed.Options, options, func(a, b TaskTraceTeamConflictOption) bool {
			return a.Author == b.Author && a.Value == b.Value
		}) {
			return binding.hasReviewAttachments(record.NodeID, record.Value)
		}
		if base == "" || record.Value == "" {
			return false
		}
		fresh := TaskTraceTeamConflict{Field: record.Field, Base: merged, Options: options}
		var value string
		var ok bool
		if record.Field == "description" {
			value, ok = reviewed.reapplyDescription(fresh, record.Value)
		} else {
			value, ok = reviewed.reapplyItemChoice(fresh, record.Value)
		}
		if !ok || !binding.hasReviewAttachments(record.NodeID, value) {
			return false
		}
		if !sameVersions {
			record.PriorReview = reviewed.reviewReceipt(record.Compared)
		}
		record.Value = value
		return true
	}
	return false
}

// Resolving a conflict does not fetch pictures. Even a previously seen
// version may still reference an attachment awaiting its first download.
func (binding *TaskTraceTeamBinding) hasReviewAttachments(node, value string) bool {
	for _, match := range taskTraceTeamConflictAttachment.FindAllStringSubmatch(value, -1) {
		if binding.LocalAttachments[taskTraceTeamLocalAttachmentKey(node, match[1])] == 0 {
			return false
		}
	}
	return true
}

// Keep the disputed base, choices and contributors pinned. A withdrawn
// version, another writer, a new disputed field or a deletion needs review.
// Reapply only the original decisions, preserving every independent update.
func (conflict TaskTraceTeamConflict) reapplyItemChoice(fresh TaskTraceTeamConflict, chosen string) (string, bool) {
	fields, before := conflict.itemDifferences()
	current, after := fresh.itemDifferences()
	if len(fields) == 0 || !slices.Equal(fields, current) || len(before) != len(after) {
		return "", false
	}
	for i, option := range conflict.Options {
		if option.Author != fresh.Options[i].Author {
			return "", false
		}
	}
	selected, merged := parseTeamItemParts(chosen), after[0]
	for part, name := range taskTraceItemChoiceNames {
		if !slices.Contains(fields, name) {
			continue
		}
		if taskTraceItemPlanner(part) != nil {
			value, ok := taskTraceReapplyPartChoice(before, after, part, selected.fields[part])
			if !ok {
				return "", false
			}
			merged.fields[part] = value
			continue
		}
		for i, version := range before {
			if version.fields[part] != after[i].fields[part] || (part == itemCompletion && version.completedAt != after[i].completedAt) {
				return "", false
			}
		}
		merged.copyField(part, selected)
	}
	return merged.render(), true
}

// An independent update can change every option while
// the reviewer is deciding. Require exactly the same edit to apply in both
// directions to every version. A withdrawn, replaced or ambiguous choice
// must still be reviewed. Always return the current, authorized version.
func (conflict TaskTraceTeamConflict) reapplyDescription(fresh TaskTraceTeamConflict, selected string) (string, bool) {
	if conflict.Base == "" || fresh.Base == "" || len(conflict.Options) == 0 || len(conflict.Options) != len(fresh.Options) {
		return "", false
	}
	before, after := []string{conflict.Base}, []string{fresh.Base}
	for i, option := range conflict.Options {
		if option.Author != fresh.Options[i].Author || option.Value == "" || fresh.Options[i].Value == "" {
			return "", false
		}
		before = append(before, option.Value)
		after = append(after, fresh.Options[i].Value)
	}
	return taskTraceReapplyChoice(before, after, taskTracePlanParagraphs, selected)
}

func taskTraceReapplyPartChoice(before, after []teamItemParts, part int, selected string) (string, bool) {
	old, fresh := make([]string, len(before)), make([]string, len(after))
	for i := range before {
		old[i], fresh[i] = before[i].fields[part], after[i].fields[part]
	}
	return taskTraceReapplyChoice(old, fresh, taskTraceItemPlanner(part), selected)
}

func taskTraceReapplyChoice(before, after []string, planner taskTraceBlockPlanner, selected string) (string, bool) {
	oldBase, newBase := before[0], after[0]
	replays := func(from, to, current, want string) bool {
		if from == to {
			return current == want
		}
		plan, ok := planner(current, []taskTraceParagraphEdit{{from, to}})
		return ok && !plan.disputed && plan.base == want
	}
	var revised string
	found := false
	for i, old := range before {
		fresh := after[i]
		if i != 0 && (!replays(oldBase, newBase, old, fresh) || !replays(newBase, oldBase, fresh, old)) {
			return "", false
		}
		if old == selected {
			revised, found = fresh, true
		}
	}
	if !found {
		return taskTraceReapplyLines(before, after, selected)
	}
	return revised, true
}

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
	"sort"
	"strings"

	"golang.org/x/net/html"
)

// Old clients can publish an incomplete list (and advance manifest.Base to it).
// Missing data is not a deletion command. Accept an explicit item operation or
// a move to another task, otherwise retain the saved item without manufacturing a conflict.
// The wire schema remains compatible with clients that do not know this guard.
func taskTraceTeamHasOutstandingRemoval(snapshots []TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest, node, id, requiredResolution string) bool {
	field := "outstanding:" + id
	for _, snapshot := range snapshots {
		if requiredResolution != "" && snapshot.ResolutionAcks[node+":"+field] != requiredResolution {
			continue
		}
		if !taskTraceTeamCan(manifest, node, id, snapshot.Actor, true) {
			continue
		}
		task, exists := taskTraceTeamTaskMap(snapshot)[node]
		if !exists || taskTraceTeamFieldValue(task, field) != "" {
			continue
		}
		if taskTraceItemRemovalRequested(task, snapshot, id) {
			return true
		}
		for _, comment := range task.Comments {
			if !comment.Deleted && taskTraceOutstandingDeletionActivity(comment.Body, id) {
				return true
			}
		}
		// Moves preserve the item ID. The source must be absent and the
		// destination writable; a different task disappearing proves nothing.
		for _, destination := range snapshot.Tasks {
			if destination.NodeID != node && taskTraceTeamFieldValue(destination, field) != "" &&
				taskTraceTeamCan(manifest, destination.NodeID, id, snapshot.Actor, true) {
				return true
			}
		}
	}
	return false
}

//nolint:gosmopolitan // Also recognize the exact activity label emitted by older clients.
func taskTraceOutstandingDeletionActivity(body, id string) bool {
	n := taskTraceItemActivityNode(body)
	if n == nil || taskTraceAttribute(n, "data-item-id") != id {
		return false
	}
	if action := taskTraceAttribute(n, "data-tasktrace-item-action"); action != "" {
		return action == "delete"
	}
	for child := range n.ChildNodes() {
		if child.Type == html.ElementNode && child.Data == "strong" && strings.TrimSpace(taskTraceText(child)) == "删除遗留事项" {
			return true
		}
	}
	return false
}

// A delete competes with retaining an item, not separately with every edit
// to that item. Apply the normal field merge to the surviving versions first.
// Never infer their starting point from an arbitrary peer after a deletion.
func taskTraceReviewItemRemoval(candidates []TaskTraceTeamSnapshot, node, field, base string, options []TaskTraceTeamConflictOption, local TaskTraceTeamTask) (string, []TaskTraceTeamConflictOption) {
	if len(options) < 3 {
		return base, options
	}
	var removal *TaskTraceTeamConflictOption
	var authors []string
	for i, option := range options {
		if option.Value == "" {
			removal = &options[i]
		} else {
			authors = append(authors, strings.Split(option.Author, "、")...)
		}
	}
	if removal == nil {
		return base, options
	}

	start := base
	var writers []TaskTraceTeamSnapshot
	for _, snapshot := range candidates {
		task := taskTraceTeamTaskMap(snapshot)[node]
		current := taskTraceTeamFieldValue(task, field)
		if current == "" {
			continue
		}
		before := snapshot.Base[node]
		previous := taskTraceTeamBaseValue(before, field)
		if previous == "" || before.inferred || strings.Contains(previous, "data-tasktrace-removed-base") {
			return base, options
		}
		if base == "" {
			// The deletion was published first. Only active writers with
			// the same confirmed prior row can provide a common ancestor.
			prior := taskTraceTeamCanonicalFieldValue(task, field, previous)
			if prior == taskTraceTeamCanonicalFieldValue(task, field, current) {
				continue
			}
			if start == "" {
				start = prior
			} else if prior != start {
				return base, options
			}
		}
		writers = append(writers, snapshot)
	}

	merged, choices, ok := taskTraceMergeItemParts(writers, node, field, start, local)
	if !ok || len(writers) == 0 {
		return base, options
	}
	if len(choices) == 0 {
		sort.Strings(authors)
		choices = append(choices, TaskTraceTeamConflictOption{Author: strings.Join(slices.Compact(authors), "、"), Value: merged})
	}
	choices = append(choices, *removal)
	taskTraceTeamSortConflictOptions(choices)
	if base == "" {
		return "", choices
	}
	return merged, choices
}

// taskTraceTeamFindMergeField distinguishes missing peer data from an actual
// deletion. Old peers may omit an item, including from the shared baseline.
// Only an authorized delete/move operation can contribute an empty version.
func taskTraceTeamFindMergeField(snapshots []TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest, node, field, base, requiredResolution string, local TaskTraceTeamTask) (string, []TaskTraceTeamConflictOption, bool) {
	return new(taskTraceMergedText).findMergeField(snapshots, manifest, node, field, base, requiredResolution, local)
}

func (result *taskTraceMergedText) findMergeField(snapshots []TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest, node, field, base, requiredResolution string, local TaskTraceTeamTask) (string, []TaskTraceTeamConflictOption, bool) {
	if !strings.HasPrefix(field, "outstanding:") {
		return result.findField(snapshots, node, field, base, requiredResolution, local)
	}
	id := strings.TrimPrefix(field, "outstanding:")
	candidates := make([]TaskTraceTeamSnapshot, 0, len(snapshots))
	for _, snapshot := range snapshots {
		if requiredResolution != "" && snapshot.ResolutionAcks[node+":"+field] != requiredResolution {
			continue
		}
		task, exists := taskTraceTeamTaskMap(snapshot)[node]
		if !exists {
			continue
		}
		if taskTraceTeamFieldValue(task, field) == "" && !taskTraceTeamHasOutstandingRemoval([]TaskTraceTeamSnapshot{snapshot}, manifest, node, id, requiredResolution) {
			continue
		}
		candidates = append(candidates, snapshot)
	}
	value, options, conflict := taskTraceTeamFindField(candidates, node, field, base, requiredResolution, local)
	if conflict {
		if merged, choices, ok := result.mergeItemParts(candidates, node, field, base, local); ok {
			return merged, choices, len(choices) > 0
		}
	}
	// A committed removal remains valid after history cleanup or revocation.
	removed := base == "" && manifest != nil && manifest.AcceptedFields[taskTraceRemovalCheckpoint(manifest.ShareID, node, id)] == "removed"
	if removed || taskTraceTeamHasOutstandingRemoval(candidates, manifest, node, id, requiredResolution) {
		if conflict {
			value, options = taskTraceReviewItemRemoval(candidates, node, field, base, options, local)
		}
		return value, options, conflict
	}
	if conflict {
		nonempty := make([]TaskTraceTeamConflictOption, 0, len(options))
		for _, option := range options {
			if option.Value != "" {
				nonempty = append(nonempty, option)
			}
		}
		if len(nonempty) == 1 {
			return nonempty[0].Value, nil, false
		}
		if len(nonempty) > 1 {
			return value, nonempty, true
		}
	}
	if value != "" {
		return value, nil, false
	}
	// A legacy writer can erase manifest.Base after this client acknowledged
	// an addition. Recover the unchanged, saved values instead of treating the
	// missing baseline as a new deletion or asking the user to choose emptiness.
	byValue := map[string][]string{}
	for _, snapshot := range candidates {
		task := taskTraceTeamTaskMap(snapshot)[node]
		stored := taskTraceTeamCanonicalFieldValue(task, field, taskTraceTeamFieldValue(task, field))
		if stored != "" {
			byValue[stored] = append(byValue[stored], snapshot.Actor)
		}
	}
	options = nil
	for stored, authors := range byValue {
		if len(byValue) == 1 {
			return stored, nil, false
		}
		sort.Strings(authors)
		options = append(options, TaskTraceTeamConflictOption{Author: strings.Join(authors, "、"), Value: stored})
	}
	taskTraceTeamSortConflictOptions(options)
	return value, options, len(options) > 1
}

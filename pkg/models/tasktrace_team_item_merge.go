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
	"time"

	"golang.org/x/net/html"
)

// Keep the existing whole-item wire format. Only split canonical values when
// concurrent edits would otherwise conflict. An absent item is a deletion,
// never an edit clearing each of its fields.
const (
	itemBody = iota
	itemNote
	itemCompletion
	itemProgress
	itemReminder
	itemFields
)

type teamItemParts struct {
	fields      [itemFields]string
	completedAt string
}

func parseTeamItemParts(value string) teamItemParts {
	var parts teamItemParts
	content, state := taskTraceTeamOutstandingState(value)
	parts.fields[itemBody], parts.fields[itemNote] = taskTraceReviewItemParts(taskTraceOutstandingItem{content: content})
	_, nodes := taskTraceTeamOutstandingNodes(`<li data-id="item"` + state + `></li>`)
	if len(nodes) != 0 {
		li := nodes[0]
		if taskTraceAttribute(li, "data-done") == "true" {
			parts.fields[itemCompletion] = "true"
			parts.completedAt = taskTraceAttribute(li, "data-completed-at")
		}
		parts.fields[itemProgress] = taskTraceAttribute(li, "data-progress")
		parts.fields[itemReminder] = taskTraceComparableSchedule(li)
	}
	return parts
}

func (p *teamItemParts) render() string {
	state := `<span data-tasktrace-outstanding-state="true" hidden`
	if p.fields[itemCompletion] == "true" {
		state += ` data-done="true"`
		if p.completedAt != "" {
			state += ` data-completed-at="` + html.EscapeString(p.completedAt) + `"`
		}
	}
	state += p.fields[itemReminder]
	if progress := p.fields[itemProgress]; progress != "" {
		state += ` data-progress="` + html.EscapeString(progress) + `"`
	}
	value := state + `></span>` + p.fields[itemBody]
	if note := p.fields[itemNote]; note != "" {
		value += `<aside data-tasktrace-outstanding-note="true" hidden>` + note + `</aside>`
	}
	return value
}

// Two checked rows can represent different completions. A stale uncheck must
// not quietly erase a later recheck. Legacy rows with no usable timestamp
// only describe a boolean, and equivalent time zones are the same event.
func (p teamItemParts) changed(part int, before teamItemParts) bool {
	if p.fields[part] != before.fields[part] {
		return true
	}
	if part != itemCompletion || p.completedAt == before.completedAt || p.completedAt == "" || before.completedAt == "" {
		return false
	}
	a, errA := time.Parse(time.RFC3339Nano, p.completedAt)
	b, errB := time.Parse(time.RFC3339Nano, before.completedAt)
	return errA == nil && errB == nil && !a.Equal(b)
}

func taskTraceItemPlanner(part int) func(string, []taskTraceParagraphEdit) (taskTraceParagraphPlan, bool) {
	switch part {
	case itemBody:
		return taskTracePlanTitle
	case itemNote:
		return taskTracePlanItemNote
	case itemReminder:
		return taskTracePlanWeeklyTimes
	default:
		return nil
	}
}

// Compare each writer with their own baseline, including a writer who has
// missed intermediate syncs. New entries and deletions still use the existing
// item identity and removal checks.
func taskTraceMergeItemParts(snapshots []TaskTraceTeamSnapshot, node, field, base string, local TaskTraceTeamTask) (string, []TaskTraceTeamConflictOption, bool) {
	return new(taskTraceMergedText).mergeItemParts(snapshots, node, field, base, local)
}

type taskTraceItemEdit struct {
	author        string
	before, after teamItemParts
}

type taskTraceItemVariants struct {
	shared, merged                   teamItemParts
	edits                            []taskTraceItemEdit
	knownBases, disputed, direct     [itemFields]bool
	concurrent, unverified, verified [itemFields]bool
}

// Keep the distinction between a fresh check and a replayed completion,
// even when both currently render as checked.
func (v *taskTraceItemVariants) observe(author string, inferred bool, before, after teamItemParts) {
	if inferred {
		for _, part := range []int{itemBody, itemNote, itemReminder} {
			if before.fields[part] != after.fields[part] {
				v.knownBases[part] = false
			}
		}
	}
	for i, value := range after.fields {
		if !after.changed(i, before) || !after.changed(i, v.shared) {
			continue
		}
		if inferred {
			v.unverified[i] = true
		} else {
			v.verified[i] = true
		}
		stale := v.shared.changed(i, before)
		if stale {
			// Keep the published completion even when another writer
			// reopens the item and we need to project review choices.
			if i == itemCompletion && v.shared.fields[i] == value {
				after.copyField(i, v.shared)
				continue
			}
			v.concurrent[i] = true
		}
		pending := v.merged.changed(i, v.shared)
		if pending && v.merged.fields[i] != value {
			v.disputed[i] = true
		}
		fromShared := !stale && !inferred
		if pending && i == itemCompletion && v.merged.fields[i] == value {
			// A check made after seeing the reopen takes precedence over
			// an offline recheck, regardless of the two devices' clocks.
			if v.direct[i] && !fromShared {
				continue
			}
			if v.direct[i] == fromShared && v.merged.completedAt != "" && (after.completedAt == "" || after.completedAt >= v.merged.completedAt) {
				continue
			}
		}
		v.direct[i] = v.direct[i] || fromShared
		v.merged.copyField(i, after)
	}
	v.edits = append(v.edits, taskTraceItemEdit{author, before, after})
}

// Group edits by component before asking a specialized text or reminder
// planner to merge them. A missing item still needs the removal checks.
func (v *taskTraceItemVariants) collect(snapshots []TaskTraceTeamSnapshot, node, field, base string, local TaskTraceTeamTask) bool {
	for _, snapshot := range snapshots {
		task := taskTraceTeamTaskMap(snapshot)[node]
		current := taskTraceTeamFieldValue(task, field)
		previous := taskTraceTeamBaseValue(snapshot.Base[node], field)
		if previous == "" && current != "" && taskTraceTeamCanonicalFieldValue(task, field, current) == taskTraceTeamCanonicalFieldValue(local, field, base) {
			continue
		}
		if current == "" || previous == "" {
			return false
		}
		if current == previous {
			continue
		}
		before := parseTeamItemParts(taskTraceTeamCanonicalFieldValue(task, field, taskTraceRetainOutstandingCompletion(previous, base)))
		after := parseTeamItemParts(taskTraceTeamCanonicalFieldValue(task, field, taskTraceRetainOutstandingCompletion(current, base)))
		v.observe(snapshot.Actor, snapshot.Base[node].inferred, before, after)
	}
	// A writer who saw the shared state can supersede it. If all writers
	// now agree, an older baseline alone is no longer a conflict.
	for part := range v.direct {
		if v.direct[part] && !v.disputed[part] {
			v.concurrent[part] = false
		}
	}
	// The replacement baseline does not prove that an old client changed
	// a particular field. Still merge independent edits with a known origin.
	for i := range v.unverified {
		v.disputed[i] = v.disputed[i] || v.concurrent[i]
		if v.unverified[i] && !v.verified[i] && !v.disputed[i] {
			v.disputed[i], v.concurrent[i] = true, true
		}
	}
	return true
}

func (result *taskTraceMergedText) mergeItemParts(snapshots []TaskTraceTeamSnapshot, node, field, base string, local TaskTraceTeamTask) (string, []TaskTraceTeamConflictOption, bool) {
	if base == "" {
		return "", nil, false
	}
	shared := parseTeamItemParts(taskTraceTeamCanonicalFieldValue(local, field, base))
	v := taskTraceItemVariants{
		shared: shared, merged: shared,
		knownBases: [itemFields]bool{itemBody: true, itemNote: true, itemReminder: true},
	}
	if !v.collect(snapshots, node, field, base, local) {
		return "", nil, false
	}
	edits, merged := v.edits, v.merged
	disputed, concurrent := v.disputed, v.concurrent
	for _, part := range []int{itemBody, itemNote, itemReminder} {
		if !disputed[part] || !v.knownBases[part] {
			continue
		}
		planner := taskTraceItemPlanner(part)
		var changes []taskTraceParagraphEdit
		var writers []int
		for i, change := range edits {
			before, after := change.before.fields[part], change.after.fields[part]
			if before != after && after != shared.fields[part] {
				changes = append(changes, taskTraceParagraphEdit{before, after})
				writers = append(writers, i)
			}
		}
		if plan, ok := planner(shared.fields[part], changes); ok {
			if part == itemNote {
				taskTraceKeepPublishedPictures(&plan, snapshots, node, field, changes)
				if !plan.disputed {
					result.edits, result.value = changes, plan.base
				}
			}
			shared.fields[part], merged.fields[part] = plan.base, plan.base
			disputed[part], concurrent[part] = plan.disputed, plan.sharedChoice
			if plan.disputed {
				// Each choice retains independent changes from other writers.
				for i := range edits {
					edits[i].before.fields[part] = plan.base
					edits[i].after.fields[part] = plan.base
				}
				for i, choice := range plan.choices {
					edits[writers[i]].after.fields[part] = choice
				}
			}
		}
	}
	if !slices.Contains(disputed[:], true) {
		return merged.render(), nil, true
	}

	// Project only disputed components onto every choice. Choosing either
	// title must preserve another member's note, progress or schedule.
	for i, conflict := range disputed {
		if conflict {
			merged.copyField(i, shared)
		}
	}
	choices := map[string][]string{}
	if slices.Contains(concurrent[:], true) {
		choices[merged.render()] = []string{taskTraceTeamSharedVersion}
	}
	for _, change := range edits {
		variant := merged
		for i, conflict := range disputed {
			if conflict && change.after.changed(i, change.before) && change.after.changed(i, shared) {
				variant.copyField(i, change.after)
			}
		}
		if variant.fields != merged.fields || variant.changed(itemCompletion, merged) {
			value := variant.render()
			choices[value] = append(choices[value], change.author)
		}
	}
	options := make([]TaskTraceTeamConflictOption, 0, len(choices))
	for value, authors := range choices {
		sort.Strings(authors)
		options = append(options, TaskTraceTeamConflictOption{Author: strings.Join(authors, "、"), Value: value})
	}
	taskTraceTeamSortConflictOptions(options)
	return merged.render(), options, true
}

func (p *teamItemParts) copyField(i int, source teamItemParts) {
	p.fields[i] = source.fields[i]
	if i == itemCompletion {
		p.completedAt = source.completedAt
	}
}

// A combined value may differ from every contributor's entire row. Acknowledge
// the original fingerprint only if all of its changed components were accepted.
func taskTraceItemDeltaAccepted(snapshot TaskTraceTeamSnapshot, task TaskTraceTeamTask, field, current, accepted string) bool {
	return taskTraceItemDeltaMatches(snapshot, task, field, current, accepted, nil)
}

func taskTraceItemDeltaMatches(snapshot TaskTraceTeamSnapshot, task TaskTraceTeamTask, field, current, accepted string, merged *taskTraceMergedText) bool {
	if !strings.HasPrefix(field, "outstanding:") || current == "" || accepted == "" {
		return false
	}
	previous := taskTraceTeamBaseValue(snapshot.Base[task.NodeID], field)
	if previous == "" {
		return false
	}
	previous = taskTraceTeamCanonicalFieldValue(task, field, previous)
	if previous == current {
		return false
	}
	partial := false
	before, after, result := parseTeamItemParts(previous), parseTeamItemParts(current), parseTeamItemParts(accepted)
	for i, value := range after.fields {
		if after.changed(i, before) && (value != result.fields[i] || (i == itemCompletion && !result.changed(i, before))) {
			if i == itemNote && merged.includes(before.fields[i], value, result.fields[i]) {
				partial = true
				continue
			}
			if planner := taskTraceItemPlanner(i); merged != nil && planner != nil {
				plan, ok := planner(result.fields[i], []taskTraceParagraphEdit{{before.fields[i], value}})
				if ok && !plan.disputed && plan.base == result.fields[i] {
					partial = true
					continue
				}
			}
			return false
		}
	}
	return merged == nil || partial
}

// A deletion can be accepted before an offline writer submits an edit.
// Undo then publishes a live row against an empty baseline. Reconstruct
// the original row only if the deleting device's accepted transition
// confirms the other writers' exact starting point.
func taskTraceRestoredItemEdits(candidates []TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest, node, id string) (string, []TaskTraceTeamSnapshot) {
	field := "outstanding:" + id
	var origin string
	var restoring, writers, absent []TaskTraceTeamSnapshot
	withdrawn := map[string]string{}
	for _, snapshot := range candidates {
		task := taskTraceTeamTaskMap(snapshot)[node]
		base, known := snapshot.Base[node]
		if !known || base.inferred {
			return "", nil
		}
		current := taskTraceTeamCanonicalFieldValue(task, field, taskTraceTeamFieldValue(task, field))
		before := taskTraceTeamCanonicalFieldValue(task, field, taskTraceTeamBaseValue(base, field))
		switch {
		case current == "":
			if before != "" {
				return "", nil // A separate writer still requests removal.
			}
			absent = append(absent, snapshot)
		case before == current:
			continue
		case before == "":
			if !taskTraceRecordWithdrawnDeletion(snapshot, task, manifest, id, withdrawn) {
				return "", nil
			}
			restoring = append(restoring, snapshot)
		default:
			if strings.Contains(before, "data-tasktrace-removed-base") || (origin != "" && origin != before) {
				return "", nil
			}
			origin = before
			writers = append(writers, snapshot)
		}
	}
	if origin == "" || len(restoring) == 0 {
		return "", nil
	}
	for _, snapshot := range absent {
		if !taskTraceOnlyRelayedDeletion(snapshot, node, id, withdrawn) {
			return "", nil
		}
	}
	// Verify a hypothetical deletion using the existing receipt format.
	// Rebase only the temporary merge inputs, leaving the wire snapshots
	// unchanged for conflict review and the next acknowledgement.
	var base TaskTraceTeamBase
	taskTraceTeamSetBaseValue(&base, field, origin)
	for _, snapshot := range restoring {
		snapshot.Base = map[string]TaskTraceTeamBase{node: base}
		key, fingerprint := taskTraceTeamFieldReceipt(snapshot, TaskTraceTeamTask{NodeID: node}, field)
		if manifest.AcceptedFields[key] != fingerprint {
			return "", nil
		}
		writers = append(writers, snapshot)
	}
	return origin, writers
}

// A removal can reach the shared list before a teammate publishes an edit.
// The deleting device then has an empty baseline when it undoes the deletion.
// Remember only a fingerprint and which parts the keep decision changed, not
// another copy of the item's text or attachments.
type taskTraceRemovedItemOrigin struct {
	Version string `json:"version"`
	Changed uint   `json:"changed"`
}

func (record *taskTraceTeamResolutionRecord) rememberRemovedOrigin(snapshots []TaskTraceTeamSnapshot, required string) {
	var origin string
	for _, snapshot := range snapshots {
		if snapshot.ResolutionAcks[record.NodeID+":"+record.Field] != required {
			continue
		}
		task, ok := taskTraceTeamTaskMap(snapshot)[record.NodeID]
		if !ok {
			continue
		}
		value := taskTraceTeamCanonicalFieldValue(task, record.Field, taskTraceTeamFieldValue(task, record.Field))
		if value == "" {
			continue
		}
		base := snapshot.Base[record.NodeID]
		before := taskTraceTeamCanonicalFieldValue(task, record.Field, taskTraceTeamBaseValue(base, record.Field))
		if before == value {
			continue
		}
		if before == "" || base.inferred || strings.Contains(before, "data-tasktrace-removed-base") ||
			(origin != "" && origin != before) || !record.reviewed(snapshot, task, value) {
			return
		}
		origin = before
	}
	if origin == "" {
		return
	}
	start, kept := parseTeamItemParts(origin), parseTeamItemParts(record.Value)
	proof := &taskTraceRemovedItemOrigin{Version: taskTraceTeamVersion(start.render())}
	for part := range start.fields {
		if start.changed(part, kept) {
			proof.Changed |= 1 << part
		}
	}
	record.RemovedOrigin = proof
}

// Reconstruct the common baseline from the unchanged parts of each side.
// Editing the same part, even after undo, still requires a real comparison.
func (record taskTraceTeamResolutionRecord) restoredItemBase(old TaskTraceTeamTask, base TaskTraceTeamBase, id, edited string) string {
	if record.RemovedOrigin == nil || taskTraceTeamBaseValue(base, record.Field) != "" ||
		!slices.ContainsFunc(old.Comments, func(comment TaskTraceTeamComment) bool {
			return !comment.Deleted && taskTraceOutstandingDeletionActivity(comment.Body, id)
		}) {
		return ""
	}
	start, local := parseTeamItemParts(record.Value), parseTeamItemParts(edited)
	for part := range start.fields {
		if record.RemovedOrigin.Changed&(1<<part) != 0 {
			start.copyField(part, local)
		}
	}
	value := start.render()
	if taskTraceTeamVersion(value) != record.RemovedOrigin.Version {
		return ""
	}
	return value
}

// A device may keep editing a losing version before receiving a decision.
// Its original baseline describes edits made both before and after the review.
// Use the exact version that this device published and the reviewer saw as the
// baseline only for this field. Never infer a reviewed task value from a
// legacy decision that has no receipt for this exact device.
func (record taskTraceTeamResolutionRecord) pendingContentEdit(binding *TaskTraceTeamBinding, previous *TaskTraceTeamSnapshot, current TaskTraceTeamSnapshot, accepted map[string]string) bool {
	item := strings.HasPrefix(record.Field, "outstanding:")
	if previous == nil || (!item && (len(record.ReviewedDevices) == 0 || len(record.Compared) == 0)) {
		return false
	}
	node, field := record.NodeID, record.Field
	old, ok := taskTraceTeamTaskMap(*previous)[node]
	if !ok {
		return false
	}
	local, ok := taskTraceTeamTaskMap(current)[node]
	if !ok {
		return false
	}
	prior := taskTraceTeamCanonicalFieldValue(old, field, taskTraceTeamFieldValue(old, field))
	edited := taskTraceTeamCanonicalFieldValue(local, field, taskTraceTeamFieldValue(local, field))
	if edited == prior || edited == taskTraceTeamCanonicalFieldValue(TaskTraceTeamTask{}, field, record.Value) {
		return false
	}
	// An empty description is a valid published revision. A missing item,
	// however, may also be a filtered view or a move, not a deletion.
	if prior == "" && field != "description" && (!item || len(record.ReviewedDevices) == 0 || len(record.Compared) == 0) {
		return false
	}
	// An intervening sync, restore or resolution must not rebase an unrelated
	// edit against a snapshot from another state.
	key := node + ":" + field
	base, exists := binding.Base[node]
	if !exists || previous.ResolutionAcks[key] != current.ResolutionAcks[key] ||
		taskTraceTeamCanonicalFieldValue(old, field, taskTraceTeamBaseValue(previous.Base[node], field)) !=
			taskTraceTeamCanonicalFieldValue(local, field, taskTraceTeamBaseValue(base, field)) {
		return false
	}
	if len(record.Compared) == 0 {
		// Legacy decisions lack a reviewed set. Let an edit since our last
		// publication compete against the original baseline, never clear it.
		return true
	}
	if !record.reviewed(*previous, old, prior) {
		return false
	}
	if item && prior == "" {
		id := strings.TrimPrefix(field, "outstanding:")
		if record.Value == "" {
			// Undoing a reviewed deletion is a new addition even when the
			// restored row exactly matches the old baseline.
			if !taskTraceItemRemovalRequested(old, *previous, id) {
				return false
			}
		} else {
			prior = record.restoredItemBase(old, base, id, edited)
			if prior == "" {
				return false
			}
			// Check both sides of the review. The editor may have been
			// offline while the deleting device saw a newer note. Only
			// rebase if this device actually removed the same original.
			expected := *previous
			taskTraceTeamSetBaseValue(&base, field, prior)
			expected.Base = map[string]TaskTraceTeamBase{node: base}
			source, fingerprint := taskTraceTeamFieldReceipt(expected, old, field)
			if accepted[source] != fingerprint {
				return false
			}
			binding.Base[node] = base
			return true
		}
	}
	if !item || edited != "" {
		taskTraceTeamSetBaseValue(&base, field, prior)
		binding.Base[node] = base
	}
	// Keep the original deletion baseline: its fingerprint is also the
	// checkpoint authorizing a removal after activity comments are cleared.
	return true
}

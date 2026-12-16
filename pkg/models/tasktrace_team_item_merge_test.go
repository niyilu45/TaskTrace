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
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTaskTraceTeamItemFieldMerge(t *testing.T) {
	const field = "outstanding:one"
	const body = "Work"
	const note = `<aside data-tasktrace-outstanding-note="true" hidden><p>memo</p></aside>`
	const repeat = ` data-reminder="2026-12-17T12:00:00Z" data-reminder-repeat="weekly"`
	state := func(attrs string) string {
		return `<span data-tasktrace-outstanding-state="true" hidden` + attrs + `></span>`
	}
	list := func(content string) string {
		return taskTraceTeamOutstandingHTML(map[string]string{"one": content}, nil)
	}
	peer := func(actor, before, after string) TaskTraceTeamSnapshot {
		return TaskTraceTeamSnapshot{Actor: actor, DeviceID: actor, Base: map[string]TaskTraceTeamBase{"root": {Outstanding: list(before)}}, Tasks: []TaskTraceTeamTask{{NodeID: "root", Outstanding: list(after)}}}
	}
	canonical := func(s string) string { return taskTraceTeamCanonicalFieldValue(TaskTraceTeamTask{}, field, s) }
	t.Run("IndependentChangesAndReplay", func(t *testing.T) {
		base := state(` data-progress="80"`) + body + note
		reset := peer("a", base, state(` data-progress="0"`)+body+note)
		schedule := peer("b", base, state(repeat+` data-progress="80"`)+body+note)
		clearNote := peer("c", base, state(` data-progress="80"`)+body)
		peers := []TaskTraceTeamSnapshot{reset, schedule, clearNote}
		manifest := &TaskTraceTeamManifest{}
		value, _, conflict := taskTraceTeamFindMergeField(peers, manifest, "root", field, base, "", TaskTraceTeamTask{})
		require.False(t, conflict)
		require.Equal(t, canonical(state(repeat+` data-progress="0"`)+body), canonical(value))
		require.True(t, taskTraceTeamRememberAcceptedField(manifest, peers, "root", field, canonical(value)))
		require.Len(t, manifest.AcceptedFields, 3)
		// A new version has re-added a note and changed the schedule and progress.
		// Replaying the three old pre-merge snapshots must not undo any of it.
		filtered := taskTraceTeamAcknowledgeSnapshots(peers, manifest)
		latest := state(` data-progress="50"`) + body + note
		got, _, conflict := taskTraceTeamFindMergeField(filtered, manifest, "root", field, latest, "", TaskTraceTeamTask{})
		require.False(t, conflict)
		require.Equal(t, canonical(latest), canonical(got))
	})
	t.Run("ReminderAndRecurrenceAreOneChoice", func(t *testing.T) {
		a := peer("writer", body, state(repeat)+body)
		b := peer("writer", body, state(` data-reminder="2026-12-17T09:00:00Z"`)+body)
		b.DeviceID = "second"
		_, choices, conflict := taskTraceTeamFindMergeField([]TaskTraceTeamSnapshot{a, b}, &TaskTraceTeamManifest{}, "root", field, body, "", TaskTraceTeamTask{})
		require.True(t, conflict)
		require.Len(t, choices, 2)
		require.Contains(t, choices[0].Value, "09:00:00")
		require.NotContains(t, choices[0].Value, "weekly")
		require.Contains(t, choices[1].Value, "weekly")
		_, reversed, _ := taskTraceTeamFindMergeField([]TaskTraceTeamSnapshot{b, a}, &TaskTraceTeamManifest{}, "root", field, body, "", TaskTraceTeamTask{})
		require.Equal(t, choices, reversed)
	})
	t.Run("LegacyMissingProgress", func(t *testing.T) {
		base := state(` data-progress="80"`) + body
		older := peer("older", body, body+note)
		modern := peer("modern", base, state(` data-progress="80"`)+"Updated")
		value, _, conflict := taskTraceTeamFindMergeField([]TaskTraceTeamSnapshot{older, modern}, &TaskTraceTeamManifest{}, "root", field, base, "", TaskTraceTeamTask{})
		require.False(t, conflict)
		require.Equal(t, canonical(state(` data-progress="80"`)+"Updated"+note), canonical(value))
	})
}

func TestTaskTraceTeamOldResolutionDoesNotRollbackNewerValue(t *testing.T) {
	const key = "root:title"
	manifest := &TaskTraceTeamManifest{}
	base := TaskTraceTeamBase{Title: "newer"}
	record := taskTraceTeamResolutionRecord{ID: "old", NodeID: "root", Field: "title", Value: "chosen"}
	observed := TaskTraceTeamSnapshot{ResolutionAcks: map[string]string{key: "old"}, Base: map[string]TaskTraceTeamBase{"root": base}}
	require.True(t, taskTraceTeamAcceptResolution(manifest, &base, key, record, []TaskTraceTeamSnapshot{observed}))
	require.Equal(t, "newer", base.Title)
	require.False(t, taskTraceTeamAcceptResolution(manifest, &base, key, record, nil))
	record.ID = "new-decision"
	require.True(t, taskTraceTeamAcceptResolution(manifest, &base, key, record, nil))
	require.Equal(t, "chosen", base.Title)
	base.Title = "subsequent"
	require.False(t, taskTraceTeamAcceptResolution(manifest, &base, key, record, nil))
	require.Equal(t, "subsequent", base.Title)
}

// Only the rejected fields already present at review time should disappear.
// Subsequent changes, including a deliberate return to an older value, must
// still go through the ordinary three-way merge.
func TestTaskTraceTeamItemEditedBeforeReceivingResolution(t *testing.T) {
	const field = "outstanding:one"
	list := func(body, note string) string {
		items := map[string]string{"keep": "Unrelated"}
		if body != "" {
			items["one"] = body + `<aside data-tasktrace-outstanding-note="true" hidden><p>` + note + `</p></aside>`
		}
		return taskTraceTeamOutstandingHTML(items, nil)
	}
	canonical := func(body, note string) string {
		item := TaskTraceTeamTask{Outstanding: list(body, note)}
		return taskTraceTeamCanonicalFieldValue(item, field, taskTraceTeamFieldValue(item, field))
	}
	peer := func(body, note string) TaskTraceTeamSnapshot {
		return TaskTraceTeamSnapshot{
			Actor: "writer", DeviceID: "device",
			Base:  map[string]TaskTraceTeamBase{"root": {Outstanding: list("Original", "Old")}},
			Tasks: []TaskTraceTeamTask{{NodeID: "root", Outstanding: list(body, note)}},
		}
	}
	previous := peer("B", "Old")
	reviewed := taskTraceTeamResolutionRecord{
		NodeID: "root", Field: field, Value: canonical("A", "Old"),
		Compared: []string{taskTraceTeamVersion(canonical("A", "Old")), taskTraceTeamVersion(canonical("B", "Old"))},
	}
	t.Run("IndependentNote", func(t *testing.T) {
		local := peer("B", "New")
		binding := &TaskTraceTeamBinding{Base: local.Base}
		require.True(t, reviewed.pendingItemEdit(binding, &previous, local))
		require.Contains(t, binding.Base["root"].Outstanding, "Unrelated")
		value, _, conflict := taskTraceTeamFindMergeField([]TaskTraceTeamSnapshot{local}, &TaskTraceTeamManifest{}, "root", field, reviewed.Value, "", local.Tasks[0])
		require.False(t, conflict)
		require.Equal(t, canonical("A", "New"), taskTraceTeamCanonicalFieldValue(local.Tasks[0], field, value))
	})
	t.Run("CompetingNote", func(t *testing.T) {
		local := peer("B", "My note")
		binding := &TaskTraceTeamBinding{Base: local.Base}
		require.True(t, reviewed.pendingItemEdit(binding, &previous, local))
		_, choices, conflict := taskTraceTeamFindMergeField([]TaskTraceTeamSnapshot{local}, &TaskTraceTeamManifest{}, "root", field, canonical("A", "Their note"), "", local.Tasks[0])
		require.True(t, conflict)
		var options []string
		for _, choice := range choices {
			options = append(options, taskTraceTeamCanonicalFieldValue(local.Tasks[0], field, choice.Value))
		}
		require.ElementsMatch(t, []string{canonical("A", "My note"), canonical("A", "Their note")}, options)
	})
	t.Run("RevertedTitle", func(t *testing.T) {
		local := peer("Original", "Old")
		binding := &TaskTraceTeamBinding{Base: local.Base}
		require.True(t, reviewed.pendingItemEdit(binding, &previous, local))
		_, choices, conflict := taskTraceTeamFindMergeField([]TaskTraceTeamSnapshot{local}, &TaskTraceTeamManifest{}, "root", field, reviewed.Value, "", local.Tasks[0])
		require.True(t, conflict)
		require.Len(t, choices, 2)
	})
	t.Run("UnseenOrUnchanged", func(t *testing.T) {
		local := peer("B", "New")
		binding := &TaskTraceTeamBinding{Base: local.Base}
		unseen := peer("Unreviewed", "Old")
		require.False(t, reviewed.pendingItemEdit(binding, &unseen, local))
		require.False(t, reviewed.pendingItemEdit(binding, nil, local))
		require.False(t, reviewed.pendingItemEdit(binding, &previous, previous))
		require.True(t, reviewed.unseenEdit(local))
		require.Equal(t, list("Original", "Old"), binding.Base["root"].Outstanding)
	})
	t.Run("DeletionAndOldDecisionKeepTheirOriginalBase", func(t *testing.T) {
		local := peer("", "")
		binding := &TaskTraceTeamBinding{Base: local.Base}
		require.True(t, reviewed.pendingItemEdit(binding, &previous, local))
		legacy := reviewed
		legacy.Compared = nil
		require.True(t, legacy.pendingItemEdit(binding, &previous, peer("B", "New")))
		require.Equal(t, list("Original", "Old"), binding.Base["root"].Outstanding)
	})
}

// Device receipts survive only as long as that device's reviewed version is
// still published, regardless of how many decisions it missed.
func TestTaskTraceTeamPendingReviewReceipts(t *testing.T) {
	const node, field = "root", "title"
	offline := TaskTraceTeamSnapshot{
		Actor: "writer", DeviceID: "desktop",
		Base:  map[string]TaskTraceTeamBase{node: {Title: "Original"}},
		Tasks: []TaskTraceTeamTask{{NodeID: node, Title: "Proposed"}},
	}
	decision := taskTraceTeamResolutionRecord{
		ID: "first", NodeID: node, Field: field, Value: "First winner",
		Compared: []string{taskTraceTeamVersion("Proposed"), taskTraceTeamVersion("First winner")},
	}
	decision.rememberReviewedDevices(taskTraceTeamResolutionRecord{}, []TaskTraceTeamSnapshot{offline})
	require.Len(t, decision.ReviewedDevices, 1)
	require.False(t, decision.unseenEdit(offline))
	other := offline
	other.DeviceID = "laptop"
	require.True(t, decision.unseenEdit(other), "the same account may submit a fresh edit on another computer")
	for i := range 10 {
		next := taskTraceTeamResolutionRecord{
			ID: "revision-" + strconv.Itoa(i), NodeID: node, Field: field, Value: "New winner",
			Compared: []string{taskTraceTeamVersion("New winner"), taskTraceTeamVersion("Other")},
		}
		next.rememberReviewedDevices(decision, []TaskTraceTeamSnapshot{offline, other})
		require.Len(t, next.ReviewedDevices, 1)
		require.False(t, next.unseenEdit(offline))
		require.True(t, next.unseenEdit(other))
		decision = next
	}
	resubmitted := offline
	resubmitted.ResolutionAcks = map[string]string{node + ":" + field: "first"}
	require.True(t, decision.unseenEdit(resubmitted), "same device may propose an old value again after reading a decision")
	changed := offline
	changed.Tasks = []TaskTraceTeamTask{{NodeID: node, Title: "New proposal"}}
	require.True(t, decision.unseenEdit(changed))
	next := taskTraceTeamResolutionRecord{NodeID: node, Field: field}
	next.rememberReviewedDevices(decision, []TaskTraceTeamSnapshot{changed})
	require.Empty(t, next.ReviewedDevices)
}

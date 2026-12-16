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

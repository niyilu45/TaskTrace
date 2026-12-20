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
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTaskTraceTeamParagraphSafety(t *testing.T) {
	const base = "<p>A</p><p>B</p>"
	const first = "<p>X</p><p>B</p>"
	const second = "<p>A</p><p>Y</p>"
	const both = "<p>X</p><p>Y</p>"
	for _, changes := range [][]taskTraceParagraphEdit{
		{{base, first}, {base, second}},
		{{base, second}, {base, first}},
		{{base, first}, {base, first}, {base, second}},
	} {
		value, ok := taskTraceMergeParagraphs(base, changes)
		require.True(t, ok)
		require.Equal(t, both, value)
	}
	for _, changes := range [][]taskTraceParagraphEdit{
		{{base, first}, {first, "<p>Z</p><p>B</p>"}},
		{{first, "<p>Z</p><p>B</p>"}, {base, first}},
		{{base, first}, {base, "<p>Z</p><p>B</p>"}},
		{{"", first}, {base, second}},
		{{base, "<p>B</p><p>A</p>"}, {base, second}},
		{{base, "<p>B</p><p>B</p>"}, {base, second}},
		{{base, "<p>A</p>"}, {base, second}},
		{{base, "<ul><li>A</li></ul><p>B</p>"}, {base, second}},
		{{base, "<p>A</p>extra<p>B</p>"}, {base, second}},
		{{base, `<p><img src="/api/v2/tasks/1/attachments/2"/></p><p>B</p>`}, {base, second}},
	} {
		_, ok := taskTraceMergeParagraphs(base, changes)
		require.False(t, ok, "ambiguous edits %#v", changes)
	}
	added, ok := taskTraceMergeParagraphs(base, []taskTraceParagraphEdit{{base, base + "<p>C</p>"}, {base, second}})
	require.True(t, ok)
	require.Equal(t, second+"<p>C</p>", added)
	_, ok = taskTraceMergeParagraphs("<p>B</p><p>A</p>", []taskTraceParagraphEdit{{base, first}})
	require.False(t, ok, "shared paragraphs moved")
	require.True(t, taskTraceParagraphDeltaAccepted(base, first, both))
	require.False(t, taskTraceParagraphDeltaAccepted(base, first, second))
	require.False(t, taskTraceParagraphDeltaAccepted(base, base, both))

	manifest := &TaskTraceTeamManifest{}
	peer := TaskTraceTeamSnapshot{Actor: "bob", DeviceID: "one", Base: map[string]TaskTraceTeamBase{"root": {Description: base}}, Tasks: []TaskTraceTeamTask{{NodeID: "root", Description: first}}}
	peers := []TaskTraceTeamSnapshot{peer}
	require.False(t, taskTraceRememberParagraphDeltas(manifest, peers, "root", "description", "pending", both))
	require.False(t, taskTraceRememberParagraphDeltas(manifest, peers, "root", "description", "", second))
	require.True(t, taskTraceRememberParagraphDeltas(manifest, peers, "root", "description", "", both))
	require.False(t, taskTraceRememberParagraphDeltas(manifest, peers, "root", "description", "", both))
	filtered := taskTraceTeamAcknowledgeSnapshots(peers, manifest)
	const latest = "<p>Newer</p><p>Y</p>"
	value, _, conflict := taskTraceTeamFindField(filtered, "root", "description", latest, "")
	require.False(t, conflict)
	require.Equal(t, latest, value)
}

func TestTaskTraceTeamParagraphAnchors(t *testing.T) {
	const base = "<p>A</p><p>B</p>"
	const published = base + "<p>Shared</p>"
	const edited = base + "<p>Updated</p>"
	const extra = "<p>More</p>"
	changes := []taskTraceParagraphEdit{{base, published + extra}, {published, edited}}
	for range 2 {
		value, ok := taskTraceMergeParagraphs(published, changes)
		require.True(t, ok)
		require.Equal(t, edited+extra, value)
		slices.Reverse(changes)
	}
	require.True(t, taskTraceParagraphDeltaAccepted(base, published+extra, published+extra))
	const moved = "<p>B</p><p>A</p>"
	value, ok := taskTraceMergeParagraphs(edited, []taskTraceParagraphEdit{{published, moved + "<p>Shared</p>"}})
	require.True(t, ok)
	require.Equal(t, moved+"<p>Updated</p>", value)
	plan, ok := taskTracePlanParagraphs(edited, []taskTraceParagraphEdit{{published, moved + "<p>Shared</p>"}, {published, "<p>C</p><p>B</p><p>Shared</p>"}})
	require.True(t, ok)
	require.True(t, plan.disputed)
	require.Equal(t, []string{moved + "<p>Updated</p>", "<p>C</p><p>B</p><p>Updated</p>"}, plan.choices)
}

func TestTaskTraceTeamParagraphAlternatives(t *testing.T) {
	const base = "<p>A</p><p>B</p><p>C</p>"
	const a = "<p>Mine</p><p>One</p><p>C</p>"
	const b = "<p>Yours</p><p>B</p><p>Two</p>"
	const mine = "<p>Mine</p><p>One</p><p>Two</p>"
	const yours = "<p>Yours</p><p>One</p><p>Two</p>"
	plan, ok := taskTracePlanParagraphs(base, []taskTraceParagraphEdit{{base, a}, {base, b}})
	require.True(t, ok)
	require.True(t, plan.disputed)
	require.False(t, plan.sharedChoice)
	require.Equal(t, "<p>A</p><p>One</p><p>Two</p>", plan.base)
	require.Equal(t, []string{mine, yours}, plan.choices)
	plan, ok = taskTracePlanParagraphs(a, []taskTraceParagraphEdit{{base, b}})
	require.True(t, ok)
	require.True(t, plan.sharedChoice)
	require.Equal(t, mine, plan.base)
	require.Equal(t, []string{yours}, plan.choices)
	plan, ok = taskTracePlanParagraphs(base, []taskTraceParagraphEdit{{base, "<p>A</p><p>C</p>"}, {base, "<p>A</p><p>Edited</p><p>Two</p>"}})
	require.True(t, ok)
	require.True(t, plan.disputed)
	require.Equal(t, []string{"<p>A</p><p>Two</p>", "<p>A</p><p>Edited</p><p>Two</p>"}, plan.choices)
}

func TestTaskTraceTeamParagraphGaps(t *testing.T) {
	const original = "<p>A</p><p>B</p><p>C</p>"
	const one = "<p>1</p><p>2</p>"
	const two = "<p>3</p>"
	for _, tc := range []struct{ name, first, second, want string }{
		{"different endings", original + one, original + two, original + one + two},
		{"replay", original + one, original + one, original + one},
		{"middle insertion", "<p>A</p>" + one + "<p>B</p><p>C</p>", "<p>A</p><p>New</p><p>C</p>", "<p>A</p>" + one + "<p>New</p><p>C</p>"},
		{"independent removal", "<p>A</p><p>C</p>", "<p>New</p><p>B</p><p>C</p>", "<p>New</p><p>C</p>"},
		{"inline picture", original + `<p><img src="tasktrace-team-attachment:pic"/></p>`, one + original, one + original + `<p><img src="tasktrace-team-attachment:pic"/></p>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, pair := range [][2]string{{tc.first, tc.second}, {tc.second, tc.first}} {
				value, ok := taskTraceMergeParagraphs(original, []taskTraceParagraphEdit{{original, pair[0]}, {original, pair[1]}})
				require.True(t, ok)
				require.Equal(t, tc.want, value)
			}
		})
	}
	require.True(t, taskTraceParagraphDeltaAccepted(original, original+one, original+two+one))
	require.False(t, taskTraceParagraphDeltaAccepted(original, original+one, original+two))
	_, ok := taskTraceMergeParagraphs(original, []taskTraceParagraphEdit{{original, original + one}, {original, original + "<p>2</p><p>4</p>"}})
	require.False(t, ok, "partially overlapping groups are not independent")
}

func TestTaskTraceTeamLegacyParagraphBaseline(t *testing.T) {
	const original = "<p>A</p><p>B</p>"
	item := func(note string) string {
		return taskTraceTeamOutstandingHTML(map[string]string{"one": `Work<aside data-tasktrace-outstanding-note="true" hidden>` + note + `</aside>`}, nil)
	}
	base := TaskTraceTeamBase{Description: original, Outstanding: item(original)}
	manifest := TaskTraceTeamManifest{Owner: "owner", Members: []string{"owner", "writer"}, Base: map[string]TaskTraceTeamBase{"root": base}, Permissions: map[string][]TaskTraceTeamMemberPermission{"root": {{Username: "owner", Owner: true, Read: true, Write: true}, {Username: "writer", Read: true, Write: true}}}}
	binding := TaskTraceTeamBinding{Base: manifest.Base}
	peer := func(actor, content string) TaskTraceTeamSnapshot {
		return TaskTraceTeamSnapshot{Actor: actor, Tasks: []TaskTraceTeamTask{{NodeID: "root", Description: content, Outstanding: item(content)}}}
	}
	first := peer("owner", "<p>X</p><p>B</p>")
	first.Base = manifest.Base
	legacy := peer("writer", "<p>A</p><p>Y</p>")
	for _, receipt := range []bool{false, true} {
		if receipt {
			key, version := taskTraceTeamFieldReceipt(legacy, legacy.Tasks[0], "title")
			manifest.AcceptedFields = map[string]string{key: version}
		}
		peers := taskTraceTeamAcknowledgeSnapshots([]TaskTraceTeamSnapshot{first, legacy}, &manifest)
		filtered := taskTraceTeamFilterSnapshotsPermissions(peers, &binding, &manifest)
		for _, field := range []string{"description", "outstanding:one"} {
			_, choices, conflict := taskTraceTeamFindMergeField(filtered, &manifest, "root", field, taskTraceTeamBaseValue(base, field), "", first.Tasks[0])
			require.True(t, conflict, field)
			require.Len(t, choices, 2, field)
		}
	}
}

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
	t.Run("RecheckedWhileOffline", func(t *testing.T) {
		completed := func(stamp string) string {
			return state(` data-done="true" data-completed-at="`+stamp+`"`) + body
		}
		first := completed("2026-12-18T07:00:00.000Z")
		same := completed("2026-12-18T15:00:00+08:00")
		again := completed("2026-12-18T07:00:00.0000001Z")
		checked := peer("a", first, again)
		open := peer("b", first, state("")+body+note)
		for _, pair := range [][]TaskTraceTeamSnapshot{{checked, open}, {open, checked}} {
			_, options, ok := taskTraceMergeItemParts(pair, "root", field, first, TaskTraceTeamTask{})
			require.True(t, ok)
			require.Len(t, options, 2)
			require.ElementsMatch(t, []string{canonical(again + note), canonical(state("") + body + note)},
				[]string{canonical(options[0].Value), canonical(options[1].Value)})
		}
		merged, options, ok := taskTraceMergeItemParts([]TaskTraceTeamSnapshot{open}, "root", field, same, TaskTraceTeamTask{})
		require.True(t, ok)
		require.Empty(t, options, "a timezone conversion is not a recheck")
		require.Equal(t, canonical(state("")+body+note), canonical(merged))
		require.False(t, taskTraceItemDeltaAccepted(checked, checked.Tasks[0], field, canonical(again), canonical(body+note)))
		require.False(t, taskTraceItemDeltaAccepted(checked, checked.Tasks[0], field, canonical(again), canonical(same+note)))
		require.True(t, taskTraceItemDeltaAccepted(checked, checked.Tasks[0], field, canonical(again), canonical(again+note)))
	})
	t.Run("AgreeAfterReopen", func(t *testing.T) {
		initial := state(` data-done="true" data-completed-at="2026-12-18T07:00:00Z" data-progress="40"`) + body
		reopened := state(` data-progress="60"`) + body
		offline := state(` data-done="true" data-completed-at="2026-12-18T08:00:00Z" data-progress="75"`) + body + note
		fresh := state(` data-done="true" data-completed-at="2026-12-18T09:00:00Z" data-progress="75"`) + body
		writers := []TaskTraceTeamSnapshot{
			peer("offline", initial, offline),
			peer("fresh", reopened, fresh),
		}
		merge := func(rows []TaskTraceTeamSnapshot) (string, []TaskTraceTeamConflictOption) {
			value, options, ok := taskTraceMergeItemParts(rows, "root", field, reopened, TaskTraceTeamTask{})
			require.True(t, ok)
			return canonical(value), options
		}
		_, options := merge(writers[:1])
		require.Len(t, options, 2, "an offline recheck alone must not erase the reopen")
		for range 2 {
			value, choices := merge(writers)
			require.Empty(t, choices)
			require.Equal(t, canonical(fresh+note), value)
			slices.Reverse(writers)
		}

		different := state(` data-done="true" data-completed-at="2026-12-18T09:00:00Z" data-progress="0"`) + body
		writers[1] = peer("fresh", reopened, different)
		_, options = merge(writers)
		require.GreaterOrEqual(t, len(options), 2)
		for _, option := range options {
			require.Contains(t, option.Value, "09:00:00Z")
			require.Contains(t, option.Value, "memo")
		}

		writers[1] = peer("legacy", reopened, fresh)
		base := writers[1].Base["root"]
		base.inferred = true
		writers[1].Base["root"] = base
		_, options = merge(writers)
		require.NotEmpty(t, options, "an inferred baseline cannot confirm the reopen")
	})
	t.Run("ReopenAndTwoChecks", func(t *testing.T) {
		initial := state(` data-done="true" data-completed-at="2026-12-18T07:00:00Z"`) + body
		published := state(` data-done="true" data-completed-at="2026-12-18T08:00:00Z"`) + body
		offline := state(` data-done="true" data-completed-at="2026-12-18T09:00:00Z"`) + body
		writers := []TaskTraceTeamSnapshot{
			peer("reopened", initial, state("")+body),
			peer("checked", initial, offline+note),
		}
		for range 2 {
			_, options, ok := taskTraceMergeItemParts(writers, "root", field, published, TaskTraceTeamTask{})
			require.True(t, ok)
			require.Len(t, options, 2)
			require.ElementsMatch(t, []string{
				canonical(published + note),
				canonical(state("") + body + note),
			}, []string{
				canonical(options[0].Value),
				canonical(options[1].Value),
			})
			slices.Reverse(writers)
		}
	})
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
	t.Run("CompetingTitlesKeepBothNoteEdits", func(t *testing.T) {
		memo := func(title, text string) string {
			return title + `<aside data-tasktrace-outstanding-note="true" hidden>` + text + `</aside>`
		}
		base := memo(body, "<p>A</p><p>B</p>")
		writers := []TaskTraceTeamSnapshot{peer("one", base, memo("Left", "<p>X</p><p>B</p>")), peer("two", base, memo("Right", "<p>A</p><p>Y</p>"))}
		manifest := &TaskTraceTeamManifest{}
		_, choices, conflict := taskTraceTeamFindMergeField(writers, manifest, "root", field, base, "", TaskTraceTeamTask{})
		require.True(t, conflict)
		require.Len(t, choices, 2)
		for _, choice := range choices {
			require.Contains(t, choice.Value, "<p>X</p><p>Y</p>")
		}
		require.True(t, taskTraceRememberParagraphDeltas(manifest, writers, "root", field, "", canonical(memo("Left", "<p>X</p><p>Y</p>"))))
		require.Len(t, manifest.AcceptedFields, 1, "a note receipt must not acknowledge the losing title")
	})
	t.Run("RemovalKeepsIndependentEdits", func(t *testing.T) {
		manifest := &TaskTraceTeamManifest{Owner: "a", ShareID: "test"}
		original := state(` data-progress="20"`) + body + note
		remove := peer("a", original, original)
		remove.Tasks[0].Outstanding = ""
		remove.Tasks[0].RemovedItems = []string{"one"}
		rename := peer("b", original, state(` data-progress="20"`)+"Renamed"+note)
		progress := peer("c", original, state(` data-progress="0"`)+body+note)
		retained := canonical(state(` data-progress="0"`) + "Renamed" + note)

		for _, published := range []bool{false, true} {
			base := original
			peers := []TaskTraceTeamSnapshot{remove, rename, progress}
			if published {
				base = ""
				peers = peers[1:]
				manifest.AcceptedFields = map[string]string{taskTraceRemovalCheckpoint("test", "root", "one"): "removed"}
			}
			value, choices, conflict := taskTraceTeamFindMergeField(peers, manifest, "root", field, base, "", TaskTraceTeamTask{})
			require.True(t, conflict)
			require.Len(t, choices, 2)
			require.Equal(t, published, value == "")
			var kept, deleted bool
			for _, choice := range choices {
				if choice.Value == "" {
					deleted = true
					continue
				}
				require.Equal(t, retained, canonical(choice.Value))
				require.Contains(t, choice.Author, "b")
				require.Contains(t, choice.Author, "c")
				kept = true
			}
			require.True(t, kept && deleted)
			slices.Reverse(peers)
			_, again, _ := taskTraceTeamFindMergeField(peers, manifest, "root", field, base, "", TaskTraceTeamTask{})
			require.Equal(t, choices, again)
		}
		// Without a common ancestor, a choice must never be synthesized
		// from a stale copy or a newly-created item with a recycled ID.
		for _, before := range []string{"Different", ""} {
			other := peer("c", before, "Other")
			_, options, conflict := taskTraceTeamFindMergeField([]TaskTraceTeamSnapshot{rename, other}, manifest, "root", field, "", "", TaskTraceTeamTask{})
			require.True(t, conflict)
			require.Len(t, options, 3)
		}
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
		require.True(t, reviewed.pendingContentEdit(binding, &previous, local, nil))
		require.Contains(t, binding.Base["root"].Outstanding, "Unrelated")
		value, _, conflict := taskTraceTeamFindMergeField([]TaskTraceTeamSnapshot{local}, &TaskTraceTeamManifest{}, "root", field, reviewed.Value, "", local.Tasks[0])
		require.False(t, conflict)
		require.Equal(t, canonical("A", "New"), taskTraceTeamCanonicalFieldValue(local.Tasks[0], field, value))
	})
	t.Run("CompetingNote", func(t *testing.T) {
		local := peer("B", "My note")
		binding := &TaskTraceTeamBinding{Base: local.Base}
		require.True(t, reviewed.pendingContentEdit(binding, &previous, local, nil))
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
		require.True(t, reviewed.pendingContentEdit(binding, &previous, local, nil))
		_, choices, conflict := taskTraceTeamFindMergeField([]TaskTraceTeamSnapshot{local}, &TaskTraceTeamManifest{}, "root", field, reviewed.Value, "", local.Tasks[0])
		require.True(t, conflict)
		require.Len(t, choices, 2)
	})
	t.Run("UnseenOrUnchanged", func(t *testing.T) {
		local := peer("B", "New")
		binding := &TaskTraceTeamBinding{Base: local.Base}
		unseen := peer("Unreviewed", "Old")
		require.False(t, reviewed.pendingContentEdit(binding, &unseen, local, nil))
		require.False(t, reviewed.pendingContentEdit(binding, nil, local, nil))
		require.False(t, reviewed.pendingContentEdit(binding, &previous, previous, nil))
		require.True(t, reviewed.unseenEdit(local))
		require.Equal(t, list("Original", "Old"), binding.Base["root"].Outstanding)
	})
	t.Run("RestoreNeedsConfirmedOrigin", func(t *testing.T) {
		writer := peer("A", "Old")
		other := peer("A", "Old")
		other.DeviceID = "second"
		prove := func(snapshots ...TaskTraceTeamSnapshot) taskTraceTeamResolutionRecord {
			record := reviewed
			record.rememberReviewedDevices(taskTraceTeamResolutionRecord{}, snapshots)
			record.rememberRemovedOrigin(snapshots, "")
			return record
		}
		record := prove(writer, other)
		require.NotNil(t, record.RemovedOrigin)
		empty := TaskTraceTeamBase{Outstanding: list("", "")}
		old := TaskTraceTeamTask{NodeID: "root"}
		require.Empty(t, record.restoredItemBase(old, empty, "one", canonical("Original", "Old")),
			"a missing row alone is not evidence that this device deleted it")
		old.Comments = []TaskTraceTeamComment{{
			Body: `<p data-tasktrace-comment-type="item-activity" data-tasktrace-item-action="delete" data-item-id="one"></p>`,
		}}
		restored := record.restoredItemBase(old, empty, "one", canonical("Original", "New"))
		require.Equal(t, canonical("Original", "Old"), taskTraceTeamCanonicalFieldValue(old, field, restored))
		require.Empty(t, record.restoredItemBase(old, empty, "one", canonical("Competing", "Old")))
		require.Empty(t, record.restoredItemBase(old, writer.Base["root"], "one", canonical("Original", "Old")))
		other.Base["root"] = TaskTraceTeamBase{Outstanding: list("Different", "Old")}
		require.Nil(t, prove(writer, other).RemovedOrigin)
		other.Base["root"] = TaskTraceTeamBase{Outstanding: list("Original", "Old"), inferred: true}
		require.Nil(t, prove(other, writer).RemovedOrigin)
		other.Base["root"] = TaskTraceTeamBase{}
		require.Nil(t, prove(writer, other).RemovedOrigin)
	})
	t.Run("DeletionAndOldDecisionKeepTheirOriginalBase", func(t *testing.T) {
		local := peer("", "")
		binding := &TaskTraceTeamBinding{Base: local.Base}
		require.True(t, reviewed.pendingContentEdit(binding, &previous, local, nil))
		legacy := reviewed
		legacy.Compared = nil
		require.True(t, legacy.pendingContentEdit(binding, &previous, peer("B", "New"), nil))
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

func TestTaskTraceGroupTextReceipts(t *testing.T) {
	const node, field = "root", "description"
	const original = "<p>Old</p><p>Tail</p>"
	const shared = "<p>Interim</p><p>Tail</p>"
	const accepted = "<p>Added</p><p>Final</p><p>End</p>"
	proposal := func(name, before, after string) TaskTraceTeamSnapshot {
		return TaskTraceTeamSnapshot{
			Actor: name, DeviceID: name,
			Base:  map[string]TaskTraceTeamBase{node: {Description: before}},
			Tasks: []TaskTraceTeamTask{{NodeID: node, Description: after}},
		}
	}
	writers := []TaskTraceTeamSnapshot{
		proposal("alice", shared, "<p>Added</p><p>Final</p><p>Tail</p>"),
		proposal("bob", original, "<p>Final</p><p>Tail</p>"),
		proposal("carol", original, "<p>Old</p><p>End</p>"),
	}
	for range 2 {
		manifest := &TaskTraceTeamManifest{}
		var merged taskTraceMergedText
		got, _, conflict := merged.findMergeField(writers, manifest, node, field, shared, "", TaskTraceTeamTask{})
		require.False(t, conflict)
		require.Equal(t, accepted, got)
		require.False(t, merged.includes(original, "<p>Other</p><p>Tail</p>", accepted))
		require.False(t, merged.includes(shared, writers[0].Tasks[0].Description, "<p>Other</p>"))
		require.True(t, merged.rememberParagraphDeltas(manifest, writers, node, field, "", got))
		require.Len(t, manifest.AcceptedFields, 3)
		filtered := taskTraceTeamAcknowledgeSnapshots(writers, manifest)
		next, _, conflict := taskTraceTeamFindField(filtered, node, field, "<p>Later revision</p>", "")
		require.False(t, conflict)
		require.Equal(t, "<p>Later revision</p>", next)
		slices.Reverse(writers)
	}
}

func TestTaskTraceGroupLineAmbiguity(t *testing.T) {
	const original = "<p>Old</p><p>Tail</p>"
	const shared = "<p>Published</p><p>Tail</p>"
	for _, text := range []string{
		"<p>Heading</p><p>Different</p><p>Tail</p>",
		"<p>Final</p><p>Final</p><p>Tail</p>",
		"<p>Old</p><p>Final</p><p>Tail</p>",
		"<p> </p><p>Final</p><p>Tail</p>",
	} {
		edits := []taskTraceParagraphEdit{
			{original, "<p>Final</p><p>Tail</p>"},
			{shared, text},
		}
		_, ok := taskTraceMergeParagraphs(shared, edits)
		require.False(t, ok, "ambiguous replacement: %s", text)
	}
}

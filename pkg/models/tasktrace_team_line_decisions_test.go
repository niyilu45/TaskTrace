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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTaskTraceLineSelections(t *testing.T) {
	const middle = `<p></p><p><img src="tasktrace-team-attachment:abc"/></p>`
	value := func(a, b string) string { return "<p>" + a + "</p>" + middle + "<p>" + b + "</p>" }
	conflict := TaskTraceTeamConflict{ID: "id", NodeID: "n", Field: "description", Base: value("One", "Two"),
		Options: []TaskTraceTeamConflictOption{{Author: "bob", Value: value("B &amp; C", "Two")}, {Author: "dan", Value: value("One", "D")}}}
	binding := TaskTraceTeamBinding{Conflicts: []TaskTraceTeamConflict{conflict}, NodeTasks: map[string]int64{"n": 9}, LocalAttachments: map[string]int64{taskTraceTeamLocalAttachmentKey("n", "abc"): 8}}
	require.Empty(t, taskTraceTeamConflictPreviews(&binding)[0].LineFields)
	binding.ConflictVersions = map[string][]string{"id": {"v1", "v2"}}
	preview := taskTraceTeamConflictPreviews(&binding)[0]
	require.Equal(t, []int{1, 4}, preview.LineFields)
	require.Contains(t, preview.BasePreview, "/api/v1/tasks/9/attachments/8")
	require.Empty(t, binding.Conflicts[0].LineFields)
	choice := TaskTraceTeamResolution{ItemChoices: map[string]int{"description:1": 1, "description:4": 2}}
	result, err := conflict.resolveValue(choice)
	require.NoError(t, err)
	require.Equal(t, value("B &amp; C", "D"), result)
	choice.ItemChoices["description:1"] = 0
	result, err = conflict.resolveValue(choice)
	require.NoError(t, err)
	require.Equal(t, conflict.Options[1].Value, result)
	choice.Value = conflict.Base
	_, err = conflict.resolveValue(choice)
	require.Error(t, err)
	for _, bad := range []map[string]int{
		{"description:1": 1}, {"note:1": 1, "note:4": 2}, {"description:1": 0, "description:3": 2},
		{"description:1": -1, "description:4": 2}, {"description:1": 1, "description:4": 3},
		{"description:1": 1, "description:4": 2, "content": 1},
	} {
		_, err = conflict.resolveValue(TaskTraceTeamResolution{ItemChoices: bad})
		require.Error(t, err)
	}
	id := func(base string) string {
		return taskTraceTeamConflictID("s", "n", "description", base, conflict.Options)
	}
	require.NotEqual(t, id(conflict.Base), id(value("Modified", "Two")))
}

func TestTaskTraceLineReviewFallback(t *testing.T) {
	const base = "<p>One<br/>Two</p>"
	for _, other := range []string{"", "<p>Different<br/>Two</p>", "<p>Two<br/>One</p>", "<p>X</p><p>Y</p>",
		"<p>X<br/>Y<br/>Z</p>", "<p>X<br/> </p>", "<p><strong>X</strong><br/>Y</p>",
		`<p><img src="tasktrace-team-attachment:abc"/><br/>Y</p>`,
		"<p>X<br/>X</p>", "<p>X<br>Y</p>", "<p>X<br/>Y", "<p class=\"other\">X<br/>Y</p>"} {
		conflict := TaskTraceTeamConflict{Field: "description", Base: base, Options: []TaskTraceTeamConflictOption{{Value: other}}}
		require.Empty(t, conflict.lineReview(nil).numbers, other)
		_, err := conflict.resolveValue(TaskTraceTeamResolution{ItemChoices: map[string]int{"description:1": 0, "description:2": 1}})
		require.Error(t, err)
		got, err := conflict.resolveValue(TaskTraceTeamResolution{Value: other})
		require.NoError(t, err)
		require.Equal(t, other, got)
	}
}

func TestTaskTraceMixedLineReviewGuard(t *testing.T) {
	dispute := func(prefix string) TaskTraceTeamConflict {
		return TaskTraceTeamConflict{Field: "description", Base: prefix + "<p>A</p><p>B</p>", Options: []TaskTraceTeamConflictOption{
			{Author: "first", Value: prefix + "<p>X</p><p>B</p>"},
			{Author: "second", Value: prefix + "<p>A</p><p>Y</p>"},
		}}
	}
	const chosen = "<p>X</p><p>Y</p>"
	old, fresh := dispute(""), dispute("<p>New</p>")
	got, ok := old.reapplyDescription(fresh, chosen)
	require.True(t, ok)
	require.Equal(t, "<p>New</p>"+chosen, got)
	_, ok = old.reapplyDescription(fresh, strings.Replace(chosen, "X", "unseen", 1))
	require.False(t, ok)
	fresh.Options[1].Author = "other"
	_, ok = old.reapplyDescription(fresh, chosen)
	require.False(t, ok)
	fresh = dispute("<p>New</p>")
	fresh.Options[0].Value = strings.Replace(fresh.Options[0].Value, "X", "revised", 1)
	_, ok = old.reapplyDescription(fresh, chosen)
	require.False(t, ok)
}

func TestTaskTraceMixedSoftBreakReview(t *testing.T) {
	versions := func(open, join, end string) []string {
		return []string{open + "A" + join + "B" + end, open + "X" + join + "B" + end, open + "A" + join + "Y" + end}
	}
	const join = "<br/>Center<br/>"
	original := versions("<p>", join, "</p>")
	for _, tc := range []struct {
		name, open, between, end string
		ok                       bool
	}{
		{"prefix", "<p>New<br/>", join, "</p>", true},
		{"suffix", "<p>", join, "<br/>New</p>", true},
		{"blank lines", "<p><br/>", join, "<br/></p>", true},
		{"separate paragraphs", "<p>", "</p><p>Center</p><p>", "</p>", false},
		{"changed attributes", `<p class="other">`, join, "</p>", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fresh := versions(tc.open, tc.between, tc.end)
			got, ok := taskTraceReapplyLines(original, fresh, "<p>X"+join+"Y</p>")
			require.Equal(t, tc.ok, ok)
			if ok {
				require.Equal(t, tc.open+"X"+tc.between+"Y"+tc.end, got)
				restored, valid := taskTraceReapplyLines(fresh, original, got)
				require.True(t, valid)
				require.Equal(t, "<p>X"+join+"Y</p>", restored)
			}
		})
	}
}

func TestTaskTraceLegacyReviewRequiresKnownSelections(t *testing.T) {
	var base, option teamItemParts
	base.fields[itemBody], base.fields[itemNote] = "Original", "<p>Initial</p>"
	option.fields[itemBody], option.fields[itemNote] = "Another", "<p>Revised</p>"
	conflict := TaskTraceTeamConflict{ID: "conflict", NodeID: "root", Field: "outstanding:x", Base: base.render(), Options: []TaskTraceTeamConflictOption{{Value: option.render()}}}
	binding := TaskTraceTeamBinding{NodeTasks: map[string]int64{"root": 1}, Conflicts: []TaskTraceTeamConflict{conflict}}
	manifest := TaskTraceTeamManifest{Owner: "owner"}
	require.Empty(t, taskTraceTeamConflictPreviews(&binding)[0].ItemFields)
	choice := TaskTraceTeamResolution{ConflictID: "conflict", ItemChoices: map[string]int{"content": 1, "note": 0}}
	_, err := taskTraceTeamPlanResolutions(&binding, &manifest, "owner", nil, []TaskTraceTeamResolution{choice})
	require.ErrorAs(t, err, new(errTaskTraceStaleResolution))
	require.Len(t, binding.Conflicts, 1)
	binding.ConflictVersions = map[string][]string{"conflict": {"one", "two"}}
	require.Equal(t, []string{"content", "note"}, taskTraceTeamConflictPreviews(&binding)[0].ItemFields)
	binding.ConflictVersions = nil
	choice = TaskTraceTeamResolution{ConflictID: "conflict", Value: option.render()}
	planned, err := taskTraceTeamPlanResolutions(&binding, &manifest, "owner", nil, []TaskTraceTeamResolution{choice})
	require.NoError(t, err)
	require.Equal(t, choice.Value, planned[0].Value)
}

func TestTaskTraceRevalidateUnchangedPictures(t *testing.T) {
	const image = `<p><img src="tasktrace-team-attachment:photo"/></p>`
	const original = "<p>Before</p>" + image + "<p>After</p>"
	snapshot := func(actor, body string) TaskTraceTeamSnapshot {
		return TaskTraceTeamSnapshot{Actor: actor, DeviceID: actor,
			Base:  map[string]TaskTraceTeamBase{"root": {Description: original}},
			Tasks: []TaskTraceTeamTask{{NodeID: "root", Description: body}}}
	}
	local := snapshot("viewer", original)
	current := []TaskTraceTeamSnapshot{
		snapshot("alice", "<p>First</p>"+image+"<p>End A</p>"),
		snapshot("bob", "<p>Second</p>"+image+"<p>End B</p>"),
		local,
	}
	manifest := &TaskTraceTeamManifest{Owner: "viewer", Base: local.Base}
	base, options, ok := taskTraceTeamFindMergeField(current, manifest, "root", "description", original, "", local.Tasks[0])
	require.True(t, ok)
	row := TaskTraceTeamConflict{NodeID: "root", Field: "description", Base: base, Options: options}
	selection := TaskTraceTeamResolution{ItemChoices: map[string]int{"description:1": 1, "description:3": 2}}
	chosen, err := row.resolveValue(selection)
	require.NoError(t, err)
	require.Contains(t, chosen, image)
	record := taskTraceTeamResolutionRecord{NodeID: "root", Field: "description", Value: chosen}
	binding := &TaskTraceTeamBinding{}
	validate := func() bool {
		return record.refreshReviewedDecision(binding, manifest, []TaskTraceTeamConflict{row}, current, local, original, "", true)
	}
	require.False(t, validate(), "sync the missing picture before publishing this choice")
	binding.LocalAttachments = map[string]int64{taskTraceTeamLocalAttachmentKey("root", "photo"): 123}
	require.True(t, validate())
	require.Equal(t, chosen, record.Value)
}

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

func TestTaskTraceTeamItemPairedNoteImages(t *testing.T) {
	image := func(digit string) string {
		return `<img src="tasktrace-team-attachment:` + strings.Repeat(digit, 64) + `"/>`
	}
	a, b, c := image("a"), image("b"), image("c")
	p := func(text string) string { return "<p>" + text + "</p>" }
	before := p("Memo")
	for _, pair := range [][2]string{{p("Left" + a), p("Right" + b)}, {p(a + "Left"), p(b + "Right")}} {
		for _, order := range [][2]string{pair, {pair[1], pair[0]}} {
			left, right := order[0], order[1]
			both := []taskTraceParagraphEdit{{before, left}, {before, right}}
			plan, ok := taskTracePlanItemNote(before, both)
			require.True(t, ok && plan.disputed)
			require.Equal(t, before, plan.base)
			require.Equal(t, []string{left, right}, plan.choices)

			plan, ok = taskTracePlanItemNote(left, both[1:])
			require.True(t, ok && plan.disputed && plan.sharedChoice)
			require.Equal(t, left, plan.base)
			require.Equal(t, []string{right}, plan.choices)
		}
	}

	// A third member independently adding a picture must not lose it
	// when either text revision is selected.
	for _, photos := range [][2]string{{"", ""}, {a, b}} {
		changes := []taskTraceParagraphEdit{
			{before, p("Left" + photos[0])},
			{before, p("Right" + photos[1])},
			{before, p("Memo" + c)},
		}
		plan, ok := taskTracePlanItemNote(before, changes)
		require.True(t, ok && plan.disputed)
		require.Equal(t, p("Memo"+c), plan.base)
		require.Equal(t, []string{p("Left" + photos[0] + c), p("Right" + photos[1] + c), plan.base}, plan.choices)
	}
}

func TestTaskTraceNoteHistoryNeverRestoresDeletedPhotos(t *testing.T) {
	img := func(digit string) string {
		return `<img src="tasktrace-team-attachment:` + strings.Repeat(digit, 64) + `"/>`
	}
	a, b, c := img("a"), img("b"), img("c")
	event := func(id, item, after string) TaskTraceTeamComment {
		return TaskTraceTeamComment{ID: id, Body: `<p data-tasktrace-comment-type="item-activity" data-item-id="` + item +
			`"></p><section data-tasktrace-review-change="1"><div data-review-field="before"><p>Memo</p></div>` +
			`<div data-review-field="after"><p>` + after + `</p></div></section>`}
	}
	pair := event("1", "entry", "Left"+a)
	add := event("2", "entry", "Memo"+c)
	for _, tc := range []struct{ published, want string }{
		{a, ""},
		{a + c, c},
	} {
		plan := taskTraceParagraphPlan{disputed: true, base: "<p>Left" + tc.published + "</p>", choices: []string{"<p>Right" + b + "</p>", "<p>Third" + tc.published + "</p>"}}
		task := TaskTraceTeamTask{NodeID: "root", Comments: []TaskTraceTeamComment{pair, add}}
		snapshots := []TaskTraceTeamSnapshot{{Tasks: []TaskTraceTeamTask{task}}}
		changes := []taskTraceParagraphEdit{{"<p>Memo</p>", plan.choices[0]}, {"<p>Memo</p>", "<p>Third</p>"}}
		taskTraceKeepPublishedPictures(&plan, snapshots, "root", "outstanding:entry", changes)
		require.Equal(t, []string{"<p>Right" + b + tc.want + "</p>", "<p>Third" + tc.want + "</p>"}, plan.choices)
	}
	for _, tc := range []struct {
		name, published, want string
		events                []TaskTraceTeamComment
	}{
		{"shared addition", a + c, b + c, []TaskTraceTeamComment{pair, add}},
		{"removed photo", a, b, []TaskTraceTeamComment{pair, add}},
		{"unrelated item", a + c, b, []TaskTraceTeamComment{pair, event("2", "other", "Memo"+c)}},
		{"deleted evidence", a + c, b, []TaskTraceTeamComment{pair, add, {ID: "2", Deleted: true}}},
		{"also part of a paired edit", a + c, b, []TaskTraceTeamComment{event("1", "entry", "Left"+a+c), add}},
		{"unknown source", a + c, b, []TaskTraceTeamComment{add}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := taskTraceParagraphPlan{disputed: true, base: "<p>Left" + tc.published + "</p>", choices: []string{"<p>Right" + b + "</p>"}}
			task := TaskTraceTeamTask{NodeID: "root", Comments: tc.events}
			snapshots := []TaskTraceTeamSnapshot{{Tasks: []TaskTraceTeamTask{task}}}
			taskTraceKeepPublishedPictures(&plan, snapshots, "root", "outstanding:entry", []taskTraceParagraphEdit{{before: "<p>Memo</p>", after: plan.choices[0]}})
			require.Equal(t, []string{"<p>Right" + tc.want + "</p>"}, plan.choices)
		})
	}
}

func TestTaskTraceTeamItemNoteImages(t *testing.T) {
	image := func(digit string) string {
		return `<img src="tasktrace-team-attachment:` + strings.Repeat(digit, 64) + `"/>`
	}
	a, b, c, d := image("a"), image("b"), image("c"), image("d")
	p := func(text string) string { return "<p>" + text + "</p>" }
	for _, tc := range []struct {
		name, before, left, right, want string
	}{
		{"append to renamed text", p("First"), p("First" + a), p("Other"), p("Other" + a)},
		{"prepend to renamed text", p("First"), p(a + "First"), p("Other"), p(a + "Other")},
		{"caption and replacement", p("Old" + a + "End"), p("New" + a + "End"), p("Old" + c + "End"), p("New" + c + "End")},
		{"caption and removal", p("Old" + a), p("New" + a), p("Old"), p("New")},
		{"append and removal", p("Old" + a), p("Old" + a + b), p("Old"), p("Old" + b)},
		{"different groups", p("First" + a + "Other" + b), p("First" + c + "Other" + b), p("First" + a + "Other" + d), p("First" + c + "Other" + d)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, attempts := range [][2]string{{tc.left, tc.right}, {tc.right, tc.left}} {
				left, right := attempts[0], attempts[1]
				both := []taskTraceParagraphEdit{{tc.before, left}, {tc.before, right}}
				plan, ok := taskTracePlanItemNote(tc.before, both)
				require.True(t, ok && !plan.disputed)
				require.Equal(t, tc.want, plan.base)
				plan, ok = taskTracePlanItemNote(left, both[1:])
				require.True(t, ok && !plan.disputed)
				require.Equal(t, tc.want, plan.base)
			}
		})
	}
	for _, tc := range []struct{ before, left, right, want string }{
		{"", p(a), p(b), p(a) + p(b)},
		{p("Caption"), p("Caption" + a), p("Caption" + b), p("Caption" + a + b)},
	} {
		one := []taskTraceParagraphEdit{{tc.before, tc.right}}
		for _, current := range []string{tc.left, tc.want} {
			plan, ok := taskTracePlanItemNote(current, one)
			require.True(t, ok && !plan.disputed)
			require.Equal(t, tc.want, plan.base)
		}
	}
	for _, pair := range [][2]string{{c, d}, {d, c}} {
		before := p("Original" + a + "Tail")
		shared := p("Renamed" + pair[0] + "Tail")
		plan, ok := taskTracePlanItemNote(shared, []taskTraceParagraphEdit{{before, p("Original" + pair[1] + "Tail")}})
		require.True(t, ok && plan.disputed && plan.sharedChoice)
		require.Equal(t, shared, plan.base)
		require.Equal(t, []string{p("Renamed" + pair[1] + "Tail")}, plan.choices)
	}
	for _, tc := range []struct{ before, left, right string }{
		{p("Heading" + a), p("Heading" + c), p("Heading" + d)},
		{p("Heading" + a), p("Heading"), p("Heading" + d)},
		{p("Heading" + a), p("First" + a), p("Second" + a)},
		{p("HeadEnd"), p("Head" + c + "End"), p("HeadEnd" + d)},
		{p("HeadEnd"), p("Head" + c + "End"), p("Rewritten")},
		{p("Heading" + a), p("First" + a), p(`Heading<img src="/api/v1/tasks/1/attachments/1"/>`)},
		{"", p("First"), p("Other")},
	} {
		plan, ok := taskTracePlanItemNote(tc.left, []taskTraceParagraphEdit{{tc.before, tc.right}})
		require.False(t, ok && !plan.disputed, "ambiguous change from %s", tc.before)
	}
}

func TestTaskTraceNoteEdgeAfterReview(t *testing.T) {
	img := func(digit string) string {
		return `<img src="tasktrace-team-attachment:` + strings.Repeat(digit, 64) + `"/>`
	}
	a, b, c, d := img("a"), img("b"), img("c"), img("d")
	x := img("e")
	edit := taskTraceParagraphEdit{"<p>Right" + b + x + "</p>", "<p>Right" + b + d + x + "</p>"}
	plan, ok := taskTracePlanItemNote("<p>Left"+a+c+"</p>", []taskTraceParagraphEdit{edit})
	require.True(t, ok && plan.disputed)
	require.Equal(t, "<p>Left"+a+c+"</p>", plan.base)
	require.Equal(t, []string{"<p>Left" + b + d + x + "</p>"}, plan.choices)
	for _, format := range []string{"<p>Memo%</p>", "<p>%</p>", "<p>Memo</p>%<p>End</p>"} {
		wrap := func(pics string) string { return strings.Replace(format, "%", pics, 1) }
		old, replaced, inserted := wrap(b+x), wrap(a+c), wrap(b+d+x)
		for _, pair := range [][2]string{{replaced, inserted}, {inserted, replaced}} {
			plan, ok := taskTracePlanItemNote(pair[0], []taskTraceParagraphEdit{{old, pair[1]}})
			require.True(t, ok && plan.disputed && plan.sharedChoice)
			require.Equal(t, pair[0], plan.base)
			require.Equal(t, []string{pair[1]}, plan.choices)

			plan, ok = taskTracePlanItemNote(old, []taskTraceParagraphEdit{{old, pair[0]}, {old, pair[1]}})
			require.True(t, ok && plan.disputed)
			require.Equal(t, pair[:], plan.choices)
		}
		for _, tc := range []struct{ live, draft, want string }{
			{a + x, b + d + x, a + d + x},
			{a + c, d + b + x, d + a + c},
			{a + c, b + x + d, a + c + d},
		} {
			plan, ok := taskTracePlanItemNote(wrap(tc.live), []taskTraceParagraphEdit{{old, wrap(tc.draft)}})
			require.True(t, ok && !plan.disputed)
			require.Equal(t, wrap(tc.want), plan.base)
		}
	}
	for _, tc := range []struct{ draft, want string }{{b + d, a + c + d}, {d + b, d + a + c}} {
		update := taskTraceParagraphEdit{"<p>Right" + b + "</p>", "<p>Right" + tc.draft + "</p>"}
		for _, published := range []string{a + c, tc.want} {
			plan, ok := taskTracePlanItemNote("<p>Left"+published+"</p>", []taskTraceParagraphEdit{update})
			require.True(t, ok && !plan.disputed)
			require.Equal(t, "<p>Left"+tc.want+"</p>", plan.base)
		}
	}
	for _, tc := range []struct{ before, after, live string }{
		{b, d, a + c},
		{b + c, c + b, a + c},
		{b + c, b + d + c, a},
		{b, d + b + c, a},
		{b, b + c + d, a + c},
	} {
		_, ok := taskTraceNoteEdgeAddition(tc.live, taskTraceParagraphEdit{tc.before, tc.after})
		require.False(t, ok)
	}
}

func TestTaskTraceNotePictureReviewKeepsIndependentChanges(t *testing.T) {
	img := func(digit string) string {
		return `<img src="tasktrace-team-attachment:` + strings.Repeat(digit, 64) + `"/>`
	}
	a, b, c, old, keep := img("a"), img("b"), img("c"), img("d"), img("e")
	p := func(text string) string { return "<p>" + text + "</p>" }
	for _, tc := range []struct {
		name, before, left, right, extra, wantLeft, wantRight string
	}{
		{"paired additions and deletion", "Memo" + old, "Left" + old + a, "Right" + old + b, "Memo", "Left" + a, "Right" + b},
		{"other picture deleted", "Memo" + old + keep, "Memo" + a + keep, "Memo" + b + keep, "Memo" + old, "Memo" + a, "Memo" + b},
		{"other picture added", "Memo" + old, "Memo" + a, "Memo" + b, "Memo" + old + c, "Memo" + a + c, "Memo" + b + c},
	} {
		t.Run(tc.name, func(t *testing.T) {
			one := taskTraceParagraphEdit{p(tc.before), p(tc.right)}
			two := taskTraceParagraphEdit{p(tc.before), p(tc.extra)}
			for _, changes := range [][]taskTraceParagraphEdit{{one, two}, {two, one}} {
				plan, ok := taskTracePlanItemNote(p(tc.left), changes)
				require.True(t, ok && plan.disputed && plan.sharedChoice)
				require.Equal(t, p(tc.wantLeft), plan.base)
				require.ElementsMatch(t, []string{p(tc.wantRight), plan.base}, plan.choices)
			}
		})
	}
	for _, tc := range []struct{ before, left, right string }{
		{"Memo" + old, "Memo" + a, "Memo"},
		{"Memo" + old + keep, "Memo" + keep + old, "Memo" + keep},
		{"Memo" + old + keep, "Memo" + keep + old, "Memo" + old},
	} {
		for _, pair := range [][2]string{{tc.left, tc.right}, {tc.right, tc.left}} {
			plan, ok := taskTracePlanItemNote(p(pair[0]), []taskTraceParagraphEdit{{p(tc.before), p(pair[1])}})
			require.False(t, ok && !plan.disputed, "a deletion competed with a move or replacement")
		}
	}
}

func TestTaskTraceTeamNoteParagraphEdits(t *testing.T) {
	image := func(digit string) string {
		return `<img src="tasktrace-team-attachment:` + strings.Repeat(digit, 64) + `"/>`
	}
	a, b, c := image("a"), image("b"), image("c")
	for _, boundary := range []string{"</p><p>", "<br/>"} {
		note := func(first, last string) string { return "<p>" + first + boundary + last + "</p>" }
		before := note("Memo"+a, "Tail")
		for _, pictures := range []string{"", b, a + b} {
			caption := taskTraceParagraphEdit{before, note("New"+a, "Tail")}
			photo := taskTraceParagraphEdit{before, note("Memo"+pictures, "Footer")}
			for _, edits := range [][]taskTraceParagraphEdit{{caption, photo}, {photo, caption}} {
				for _, tc := range []struct {
					shared  string
					pending []taskTraceParagraphEdit
				}{{before, edits}, {edits[0].after, edits[1:]}} {
					plan, ok := taskTracePlanItemNote(tc.shared, tc.pending)
					require.True(t, ok && !plan.disputed)
					require.Equal(t, note("New"+pictures, "Footer"), plan.base)
				}
			}
		}

		// Only the replacement is disputed. Project both independent edits
		// onto the published option and the other writer's replacement.
		left, right := note("Memo"+b, "Tail"), note("Memo"+c, "Tail")
		extra := note("New"+a, "Footer")
		plan, ok := taskTracePlanItemNote(left, []taskTraceParagraphEdit{{before, right}, {before, extra}})
		require.True(t, ok && plan.disputed && plan.sharedChoice)
		require.Equal(t, note("New"+b, "Footer"), plan.base)
		require.Equal(t, []string{note("New"+c, "Footer"), plan.base}, plan.choices)
		// Descriptions have their own merge rules and must not inherit the note refinement.
		plan, ok = taskTracePlanParagraphs(left, []taskTraceParagraphEdit{{before, extra}})
		require.True(t, ok && plan.disputed)
	}
	for _, tc := range []struct{ original, left, right string }{
		{"Memo", "Left", "Right"},
		{"First<br/>Second", "First<br/>New<br/>Second", "First<br/>Other<br/>Second"},
		{"First<br/>Second", "First", "First<br/>Updated"},
		{"First<br/>Second", "Second<br/>First", "First<br/>Updated"},
		{"Same<br/>Same", "New<br/>Same", "Same<br/>Updated"},
		{"<b>First<br/>Second</b>", "<b>New<br/>Second</b>", "<b>First<br/>Updated</b>"},
	} {
		wrap := func(line string) string { return "<p>Heading</p><p>" + line + "</p>" }
		plan, ok := taskTracePlanItemNote(wrap(tc.left), []taskTraceParagraphEdit{{wrap(tc.original), wrap(tc.right)}})
		require.False(t, ok && !plan.disputed, "ambiguous note merged: %s", tc.original)
	}
}

func TestTaskTraceSharedSoftLines(t *testing.T) {
	for _, tc := range []struct{ base, first, second, want string }{
		{"First<br/>Second", "First<br/>New<br/>Second", "First<br/>Updated", "First<br/>New<br/>Updated"},
		{"First", "Updated", "First<br/>Next", "Updated<br/>Next"},
		{"First<br/>Second", "First", "Updated<br/>Second", "Updated"},
		{"First<br/>Second", "First<br/>New<br/>Second", "First<br/>Second<br/>End", "First<br/>New<br/>Second<br/>End"},
	} {
		wrap := func(body string) string { return "<p>Heading</p><p>" + body + "</p>" }
		for _, plan := range []taskTraceBlockPlanner{taskTracePlanItemNote, taskTracePlanParagraphs} {
			for _, pair := range [][2]string{{tc.first, tc.second}, {tc.second, tc.first}} {
				edits := []taskTraceParagraphEdit{{wrap(tc.base), wrap(pair[0])}, {wrap(tc.base), wrap(pair[1])}}
				result, ok := plan(wrap(tc.base), edits)
				require.True(t, ok && !result.disputed)
				require.Equal(t, wrap(tc.want), result.base)
				result, ok = plan(wrap(pair[0]), edits[1:])
				require.True(t, ok && !result.disputed)
				require.Equal(t, wrap(tc.want), result.base)
			}
		}
	}
}

func TestTaskTraceTeamNotePublishedAppend(t *testing.T) {
	image := func(digit string) string {
		return `<img src="tasktrace-team-attachment:` + strings.Repeat(digit, 64) + `"/>`
	}
	a, b, c, old := image("a"), image("b"), image("c"), image("d")
	note := func(images string) string { return "<p>Heading</p><p>Memo" + images + "<br/>Tail</p>" }
	event := func(id, after string) TaskTraceTeamComment {
		return TaskTraceTeamComment{ID: id, Body: `<p data-tasktrace-comment-type="item-activity" data-item-id="entry"></p>` +
			`<section data-tasktrace-review-change="1"><div data-review-field="before">` + note(old) +
			`</div><div data-review-field="after">` + note(after) + `</div></section>`}
	}
	for _, tc := range []struct{ name, addition, live, want string }{
		{"append", old + c, a + c, b + c},
		{"removed", old + c, a, b},
		{"another replacement", c, a + c, b},
		{"reordered", old + c, c + a, b},
		{"unproven", old + c, a + image("e"), b},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := taskTraceParagraphPlan{disputed: true, base: note(tc.live), choices: []string{note(b)}}
			task := TaskTraceTeamTask{NodeID: "root", Comments: []TaskTraceTeamComment{event("1", a), event("2", tc.addition)}}
			snapshots := []TaskTraceTeamSnapshot{{Tasks: []TaskTraceTeamTask{task}}}
			taskTraceKeepPublishedPictures(&plan, snapshots, "root", "outstanding:entry", []taskTraceParagraphEdit{{note(old), note(b)}})
			require.Equal(t, []string{note(tc.want)}, plan.choices)
		})
	}
}

func TestTaskTraceStaggeredLines(t *testing.T) {
	for _, planner := range []taskTraceBlockPlanner{taskTracePlanItemNote, taskTracePlanParagraphs} {
		current := "<p>First<br/>Tail</p>"
		offline := taskTraceParagraphEdit{"<p>Old<br/>Tail</p>", "<p>Second<br/>Tail</p>"}
		extra := taskTraceParagraphEdit{current, "<p>Added<br/>First<br/>Tail</p>"}
		for _, changes := range [][]taskTraceParagraphEdit{{offline, extra}, {extra, offline}} {
			plan, ok := planner(current, changes)
			require.True(t, ok && plan.disputed && plan.sharedChoice)
			require.Equal(t, extra.after, plan.base)
			require.ElementsMatch(t, []string{extra.after, "<p>Added<br/>Second<br/>Tail</p>"}, plan.choices)
		}
		// A stale writer removing a line that was replaced in the meantime
		// may not erase the replacement even if someone else appends.
		plan, ok := planner(current, []taskTraceParagraphEdit{
			{"<p>First<br/>Old</p>", "<p>First</p>"},
			{current, "<p>First<br/>Tail<br/>More</p>"},
		})
		require.True(t, ok && plan.disputed)
		require.Equal(t, "<p>First<br/>Tail<br/>More</p>", plan.base)
		require.Contains(t, plan.choices, "<p>First<br/>More</p>")
	}
}

func TestTaskTraceNoteCaptionAndNewLine(t *testing.T) {
	photo := `<img src="tasktrace-team-attachment:` + strings.Repeat("d", 64) + `"/>`
	before := "<p>Caption<br/>Tail</p>"
	photoEdit := taskTraceParagraphEdit{before, "<p>Caption" + photo + "<br/>Tail</p>"}
	textEdit := taskTraceParagraphEdit{before, "<p>Revised<br/>Tail<br/>More</p>"}
	for _, changes := range [][]taskTraceParagraphEdit{{textEdit, photoEdit}, {photoEdit, textEdit}} {
		plan, ok := taskTracePlanItemNote(before, changes)
		require.True(t, ok && !plan.disputed)
		require.Equal(t, "<p>Revised"+photo+"<br/>Tail<br/>More</p>", plan.base)
		plan, ok = taskTracePlanParagraphs(before, changes)
		require.True(t, ok && plan.disputed, "description must keep its own merge rules")
	}
	for _, other := range []string{
		"<p>Different" + photo + "<br/>Tail</p>",
		"<p>Caption<br/>Tail" + photo + "</p>",
	} {
		plan, ok := taskTracePlanItemNote(other, []taskTraceParagraphEdit{{before, "<p>Revised" + photo + "<br/>Tail<br/>More</p>"}})
		require.False(t, ok && !plan.disputed, "do not hide a different caption or moved picture")
	}
}

func TestTaskTraceStaggeredLineAgreement(t *testing.T) {
	for _, boundary := range []string{
		"</p><p>",
		"<br/>",
	} {
		body := func(lines ...string) string { return "<p>" + strings.Join(lines, boundary) + "</p>" }
		shared := body("Interim", "Tail")
		offline := taskTraceParagraphEdit{
			before: body("Original", "Tail"),
			after:  body("Final", "Tail"),
		}
		direct := taskTraceParagraphEdit{
			before: shared,
			after:  body("Final", "Tail", "Added"),
		}
		for _, planner := range []taskTraceBlockPlanner{
			taskTracePlanParagraphs,
			taskTracePlanItemNote,
		} {
			for _, edits := range [][]taskTraceParagraphEdit{
				{
					offline,
					direct,
				},
				{
					direct,
					offline,
				},
			} {
				plan, ok := planner(shared, edits)
				require.True(t, ok && !plan.disputed)
				require.Equal(t, direct.after, plan.base)
			}

			// Prepending next to the replacement is also unambiguous when
			// both editors explicitly chose the same first line.
			top := direct
			top.after = body("Added", "Final", "Tail")
			combined, ok := planner(shared, []taskTraceParagraphEdit{top, offline})
			require.True(t, ok && !combined.disputed)
			require.Equal(t, top.after, combined.base)
			combined, ok = planner(top.after, []taskTraceParagraphEdit{offline})
			require.True(t, ok && !combined.disputed)
			require.Equal(t, top.after, combined.base)

			// Matching older drafts cannot overrule the published line.
			stale := direct
			stale.before = body("Older", "Tail")
			edits := []taskTraceParagraphEdit{
				offline,
				stale,
			}
			plan, ok := planner(shared, edits)
			require.True(t, ok && plan.disputed && plan.sharedChoice)
			require.Equal(t, body("Interim", "Tail", "Added"), plan.base)
			require.Contains(t, plan.choices, direct.after)

			stale.after = body("Third", "Tail")
			plan, ok = planner(shared, []taskTraceParagraphEdit{
				offline,
				direct,
				stale,
			})
			require.True(t, ok && plan.disputed)
			require.Contains(t, plan.choices, direct.after)
			require.Contains(t, plan.choices, body("Third", "Tail", "Added"))

			current := body("Interim")
			one := taskTraceParagraphEdit{
				before: body("Original"),
				after:  body("Final"),
			}
			two := taskTraceParagraphEdit{
				before: current,
				after:  body("Final", "Added"),
			}
			edits = []taskTraceParagraphEdit{
				one,
				two,
			}
			plan, ok = planner(current, edits)
			require.True(t, ok && !plan.disputed)
			require.Equal(t, two.after, plan.base)
			plan, ok = planner(two.after, edits[:1])
			require.True(t, ok && !plan.disputed)
			require.Equal(t, two.after, plan.base)

			for _, extra := range []string{
				"Original",
				"Final",
				" ",
			} {
				edits[1].after = body("Final", extra)
				plan, ok = planner(current, edits)
				require.False(t, ok && !plan.disputed, "ambiguous extension %q", extra)
			}
		}
	}
}

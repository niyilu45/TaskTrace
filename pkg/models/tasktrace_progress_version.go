// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
	"xorm.io/xorm"
)

func taskTraceProgressVersionHeading(body string) (*html.Node, string) {
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return nil, ""
	}
	heading := taskTraceFirstHeading(doc)
	if heading == nil || taskTraceIsOutstandingDocument(doc) {
		return nil, ""
	}
	match := taskTraceDailyHeading.FindStringSubmatch(strings.TrimSpace(taskTraceText(heading)))
	if len(match) != 2 {
		return nil, ""
	}
	if _, err := time.Parse(time.DateOnly, match[1]); err != nil {
		return nil, ""
	}
	return heading, match[1]
}

// Match mergedDay's creation order, including browser timestamp precision.
func newerProgressVersion(a, b *TaskComment) bool {
	if b == nil {
		return true
	}
	left, right := a.Created.UnixMilli(), b.Created.UnixMilli()
	if left != right {
		return left > right
	}
	first, marked := taskTraceTeamReadMarker(a.Comment)
	if marked {
		if second, ok := taskTraceTeamReadMarker(b.Comment); ok && first.ID != second.ID {
			return first.ID > second.ID
		}
	}
	return a.ID > b.ID
}

type taskTraceProgressVersions struct {
	selected *TaskComment
	index    taskTraceRevisionIndex
	heads    []string
	empty    bool
}

// A retry and a new edit must agree on which revisions are still visible.
func taskTraceDailyProgressVersions(s *xorm.Session, date, author string, history []*TaskComment) (taskTraceProgressVersions, error) {
	type version struct {
		row     *TaskComment
		marker  taskTraceTeamMarkerValue
		heading *html.Node
	}
	index := taskTraceRevisionIndex{}
	var versions []version
	var legacyAuthors []int64
	for _, row := range history {
		marker, marked := taskTraceTeamReadMarker(row.Comment)
		if marked {
			index[marker.ID] = taskTraceRevision{} // Known IDs outside this day are not ancestors.
		}
		if !strings.Contains(row.Comment, date) {
			continue
		}
		heading, day := taskTraceProgressVersionHeading(row.Comment)
		if day != date {
			continue
		}
		if marker.Author == "" {
			legacyAuthors = append(legacyAuthors, row.AuthorID)
		}
		versions = append(versions, version{row, marker, heading})
	}
	users, err := getUsersOrLinkSharesFromIDs(s, legacyAuthors)
	if err != nil {
		return taskTraceProgressVersions{}, err
	}

	// Numeric ids only identify older local records. A synced revision may
	// arrive later than its successor, so honor its shared id across imports.
	absorbedTeam := map[string]bool{}
	absorbedLocal := map[int64]*TaskComment{}
	matching := versions[:0]
	for _, v := range versions {
		name := v.marker.Author
		if u := users[v.row.AuthorID]; name == "" && u != nil {
			name = u.Username
		}
		if !taskTraceTeamMembersEqual(author, name) {
			continue
		}
		parents := taskTraceParentVersions(v.heading)
		if v.marker.ID != "" {
			index[v.marker.ID] = taskTraceRevision{v.row, date, name, v.marker.ID, parents}
		}
		if v.row.ProgressArchived {
			continue
		}
		matching = append(matching, v)
		for _, id := range parents {
			if id != v.marker.ID {
				absorbedTeam[id] = true
			}
		}
		for value := range strings.SplitSeq(taskTraceAttribute(v.heading, "data-tasktrace-merged"), ",") {
			if id, _ := strconv.ParseInt(strings.TrimSpace(value), 10, 64); id > 0 && newerProgressVersion(v.row, absorbedLocal[id]) {
				absorbedLocal[id] = v.row
			}
		}
	}
	var selected *TaskComment
	var heads []string
	for _, v := range matching {
		if absorbedTeam[v.marker.ID] {
			continue
		}
		if source := absorbedLocal[v.row.ID]; v.marker.ID == "" && source != nil && newerProgressVersion(source, v.row) {
			continue
		}
		if v.marker.ID != "" {
			heads = append(heads, v.marker.ID)
		}
		if newerProgressVersion(v.row, selected) {
			selected = v.row
		}
	}
	return taskTraceProgressVersions{
		selected: selected,
		index:    index,
		heads:    heads,
		empty:    len(matching) == 0,
	}, nil
}

func (tc *TaskComment) checkLiveProgressReplay(s *xorm.Session, marker taskTraceTeamMarkerValue, history []*TaskComment) error {
	if !taskTraceTeamEnabled() {
		return nil
	}
	if err := taskTraceMarkArchivedProgress(s, history); err != nil {
		return err
	}
	if tc.ProgressArchived {
		return errTaskTraceCommentConflict{}
	}
	_, date := taskTraceProgressVersionHeading(tc.Comment)
	if date == "" || taskTraceTeamMembershipName(marker.Author) == "" {
		return nil
	}
	current, err := taskTraceDailyProgressVersions(s, date, marker.Author, history)
	if err != nil {
		return err
	}
	if current.selected == tc {
		return nil
	}
	// A lower-clock sibling still contributes to the merged day. Older
	// unrelated entries and revisions absorbed by another writer do not.
	if current.selected != nil && len(current.heads) > 1 {
		if _, marked := taskTraceTeamReadMarker(current.selected.Comment); marked &&
			slices.Contains(current.index.branches(current.heads), marker.ID) {
			return nil
		}
	}
	shared, err := taskTraceCommentOnTeamTask(s, tc.TaskID)
	if err != nil || !shared {
		return err
	}
	return errTaskTraceCommentConflict{}
}

// Shared edits append a new revision. Compare the previous revision for this
// day and author only, inside the create transaction, after idempotent replay.
func (tc *TaskComment) checkDailyProgressBase(s *xorm.Session, author string, history []*TaskComment) error {
	submitted, date := taskTraceProgressVersionHeading(tc.Comment)
	if date == "" || taskTraceTeamMembershipName(author) == "" {
		return nil
	}
	if err := taskTraceMarkArchivedProgress(s, history); err != nil {
		return err
	}
	current, err := taskTraceDailyProgressVersions(s, date, author, history)
	if err != nil {
		return err
	}
	previous := ""
	if current.selected != nil {
		previous = current.selected.Comment
	}
	if !tc.matchesCommentDigest(previous) || !current.index.reviewed(submitted, current.heads) {
		return errTaskTraceCommentConflict{}
	}
	// An offline first save cannot name a real parent. Only a guarded write
	// against a genuinely empty day may claim this origin. Imported history,
	// local saves and older unguarded revisions keep their existing semantics.
	if current.empty && tc.ExpectedCommentSHA256 != "" && taskTraceTeamEnabled() &&
		len(taskTraceParentVersions(submitted)) == 0 && strings.TrimSpace(taskTraceAttribute(submitted, "data-tasktrace-merged")) == "" {
		marker, marked := taskTraceTeamReadMarker(tc.Comment)
		if !marked || strings.HasPrefix(marker.ID, "local-progress-") {
			return nil
		}
		shared, err := taskTraceCommentOnTeamTask(s, tc.TaskID)
		if err != nil {
			return err
		}
		if shared {
			tc.Comment = taskTraceFirstProgressOrigin(tc.Comment)
		}
	}
	return nil
}

// Lineage is scoped to a task, date and author. A missing parent is already
// understood by the web, floating and export readers. Change only the opening
// tag so image markup, whitespace, references and the retry ID stay intact.
func taskTraceFirstProgressOrigin(body string) string {
	const attr = "data-tasktrace-team-merged"
	z := html.NewTokenizer(strings.NewReader(body))
	offset := 0
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			return body
		}
		start := offset
		offset += len(z.Raw())
		if kind != html.StartTagToken {
			continue
		}
		token := z.Token()
		if token.Data != "h3" {
			continue
		}
		for i, a := range token.Attr {
			if a.Key == attr {
				token.Attr[i].Val = taskTraceEmptyDayOrigin
				return body[:start] + token.String() + body[offset:]
			}
		}
		token.Attr = append(token.Attr, html.Attribute{Key: attr, Val: taskTraceEmptyDayOrigin})
		return body[:start] + token.String() + body[offset:]
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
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

// Shared edits append a new revision. Compare the previous revision for this
// day and author only, inside the create transaction, after idempotent replay.
func (tc *TaskComment) checkDailyProgressBase(s *xorm.Session, author string, history []*TaskComment) error {
	submitted, date := taskTraceProgressVersionHeading(tc.Comment)
	if date == "" || taskTraceTeamMembershipName(author) == "" {
		return nil
	}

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
		return err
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
		matching = append(matching, v)
		parents := taskTraceParentVersions(v.heading)
		if v.marker.ID != "" {
			index[v.marker.ID] = taskTraceRevision{v.row, date, name, v.marker.ID, parents}
		}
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
	previous := ""
	if selected != nil {
		previous = selected.Comment
	}
	if !tc.matchesCommentDigest(previous) || !index.reviewed(submitted, heads) {
		return errTaskTraceCommentConflict{}
	}
	return nil
}

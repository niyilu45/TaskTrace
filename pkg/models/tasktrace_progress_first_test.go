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
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"code.vikunja.io/api/pkg/db"
	"github.com/stretchr/testify/require"
)

func TestTaskTraceFirstDailyProgressOrigin(t *testing.T) {
	actor, binding, _, _ := taskTraceSharedParentForSubtask(t, true)
	s := db.NewSession()
	defer s.Close()
	digest := func(base string) string {
		return fmt.Sprintf("%x", sha256.Sum256([]byte(base)))
	}
	post := func(taskID int64, body, version string) *TaskComment {
		t.Helper()
		row := &TaskComment{TaskID: taskID, Comment: body, ExpectedCommentSHA256: version}
		can, err := row.CanCreate(s, actor)
		require.NoError(t, err)
		require.True(t, can)
		require.NoError(t, row.Create(s, actor))
		return row
	}
	shared := binding.RootTaskID
	raw := func(day, attr, key string) string {
		body := `<h3` + attr + `>每日进展 · 2026-12-` + day + `</h3>` + "\n" + `<p> A &amp; B </p><img src="/api/v2/tasks/1/attachments/7">` //nolint:gosmopolitan
		return taskTraceTeamAddMarker(body, key, actor.Username)
	}

	const attr = ` data-tasktrace-team-merged="tasktrace-empty-day-v1"`
	initial := raw("16", "", "first")
	stored := post(shared, initial, digest(""))
	require.Equal(t, raw("16", attr, "first"), stored.Comment)
	retry := post(shared, initial, digest(""))
	require.True(t, retry.creationReplayed)
	require.Equal(t, stored.ID, retry.ID)
	require.Equal(t, stored.Comment, retry.Comment)
	// A second save from the same editor uses the exact returned baseline.
	next := raw("16", ` data-tasktrace-team-merged="first"`, "next")
	require.Equal(t, next, post(shared, next, digest(stored.Comment)).Comment)

	empty := raw("17", ` class="title" data-tasktrace-team-merged=""`, "empty")
	require.Equal(t, raw("17", ` class="title"`+attr, "empty"), post(shared, empty, digest("")).Comment)
	personal := raw("18", "", "unshared")
	require.Equal(t, personal, post(2, personal, digest("")).Comment)
	for _, body := range []string{
		raw("19", "", "local-progress-personal"),
		raw("20", ` data-tasktrace-merged="123"`, "numeric-history"),
		raw("21", ` data-tasktrace-team-merged="missing"`, "named-history"),
	} {
		require.Equal(t, body, post(shared, body, digest("")).Comment)
	}
	legacy := raw("22", "", "unguarded")
	require.Equal(t, legacy, post(shared, legacy, "").Comment)
	revised := strings.Replace(legacy, "<p> A &amp; B </p>", "<p>Edited</p>", 1)
	revised = taskTraceTeamAddMarker(taskTraceTeamCommentContent(revised), "revised", actor.Username)
	require.Equal(t, revised, post(shared, revised, digest(legacy)).Comment)
}

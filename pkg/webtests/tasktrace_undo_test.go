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

package webtests

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"code.vikunja.io/api/pkg/models"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func undoRequest(t *testing.T, e *echo.Echo, method, path, body, token, group string, record bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	if method == http.MethodPatch {
		req.Header.Set("Content-Type", "application/merge-patch+json")
	} else {
		req.Header.Set("Content-Type", "application/json")
	}
	if record {
		req.Header.Set("X-TaskTrace-Undo", "1")
	}
	if group != "" {
		req.Header.Set("X-TaskTrace-Undo-Group", group)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func undoStatus(t *testing.T, e *echo.Echo, token string) models.TaskTraceUndo {
	t.Helper()
	rec := undoRequest(t, e, http.MethodGet, "/api/v2/tasktrace/undo", "", token, "", false)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	var status models.TaskTraceUndo
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &status))
	return status
}

func TestTaskTraceUndoProgressReplay(t *testing.T) {
	e, err := setupTestEnv()
	require.NoError(t, err)
	token := humaTokenFor(t, &testuser1)

	marker := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"id":%q,"author":%q}`, uuid.NewString(), testuser1.Username)))
	body, err := json.Marshal(map[string]string{"comment": "<h3>Daily progress</h3><p>Retried progress</p><!--tasktrace-team:" + marker + "-->"})
	require.NoError(t, err)
	const commentsPath = "/api/v2/tasks/1/comments"
	first := undoRequest(t, e, http.MethodPost, commentsPath, string(body), token, uuid.NewString(), true)
	require.Equal(t, http.StatusCreated, first.Code, first.Body.String())
	var saved models.TaskComment
	require.NoError(t, json.Unmarshal(first.Body.Bytes(), &saved))
	require.Positive(t, saved.ID)
	status := undoStatus(t, e, token)
	require.Equal(t, 1, status.Count)

	replay := undoRequest(t, e, http.MethodPost, commentsPath, string(body), token, uuid.NewString(), true)
	require.Equal(t, http.StatusCreated, replay.Code, replay.Body.String())
	var replayed models.TaskComment
	require.NoError(t, json.Unmarshal(replay.Body.Bytes(), &replayed))
	require.Equal(t, saved.ID, replayed.ID)
	require.Equal(t, status, undoStatus(t, e, token))
	changed := strings.Replace(string(body), "Retried progress", "Different body", 1)
	conflict := undoRequest(t, e, http.MethodPost, commentsPath, changed, token, uuid.NewString(), true)
	require.Equal(t, http.StatusConflict, conflict.Code, conflict.Body.String())
	require.Contains(t, conflict.Body.String(), `"code":4098`)
	require.Equal(t, status, undoStatus(t, e, token))

	// A new revision may replace the saved HTML only when its source is
	// still current. A stale window may neither overwrite nor delete it.
	path := fmt.Sprintf("%s/%d", commentsPath, saved.ID)
	for i, method := range []string{http.MethodPut, http.MethodPut, http.MethodDelete} {
		next := changed
		switch i {
		case 1:
			next = string(body)
		case 2:
			next = ""
		}
		req := httptest.NewRequest(method, path, strings.NewReader(next))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-TaskTrace-Comment-SHA256", fmt.Sprintf("%x", sha256.Sum256([]byte(saved.Comment))))
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if i == 0 {
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			continue
		}
		require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), `"code":4098`)
	}
	read := humaRequest(t, e, http.MethodGet, path, "", token, "")
	require.Equal(t, http.StatusOK, read.Code)
	require.Contains(t, read.Body.String(), "Different body")
}

func TestTaskTraceProgressConcurrentAppend(t *testing.T) {
	e, err := setupTestEnv()
	require.NoError(t, err)
	token := humaTokenFor(t, &testuser1)
	const path = "/api/v2/tasks/1/comments"
	post := func(body, base string, status int) models.TaskComment {
		t.Helper()
		data, err := json.Marshal(map[string]string{"comment": body})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(data)))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		if base != "no-header" {
			req.Header.Set("X-TaskTrace-Comment-SHA256", fmt.Sprintf("%x", sha256.Sum256([]byte(base))))
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		require.Equal(t, status, rec.Code, rec.Body.String())
		if status == http.StatusConflict {
			require.Contains(t, rec.Body.String(), `"code":4098`)
			return models.TaskComment{}
		}
		var saved models.TaskComment
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &saved))
		return saved
	}
	note := func(day, author, id, previous string) string {
		t.Helper()
		data, err := json.Marshal(map[string]string{"author": author, "id": id, "editor": testuser1.Username})
		require.NoError(t, err)
		return fmt.Sprintf("<h3 data-tasktrace-team-merged=\"%s\">每日进展 · 2026-12-%s</h3><p>%s</p><!--tasktrace-team:%s-->", previous, day, id, base64.RawURLEncoding.EncodeToString(data)) //nolint:gosmopolitan
	}

	first := post(note("01", "alice", "first", ""), "", http.StatusCreated)
	post(note("01", "ALICE@example.com", "second-window", ""), "", http.StatusConflict)
	post(note("02", "alice", "tomorrow", ""), "", http.StatusCreated)
	post(note("01", "bob", "other-author", ""), "", http.StatusCreated)
	second := post(note("01", "DOMAIN\\alice", "second", "first"), first.Comment, http.StatusCreated)
	post(note("01", "alice", "stale", "first"), first.Comment, http.StatusConflict)
	replay := post(second.Comment, first.Comment, http.StatusCreated)
	require.Equal(t, second.ID, replay.ID, "a lost response is replayed before checking the base")
	post(note("01", "alice", "third", "second"), second.Comment, http.StatusCreated)

	// An older shared revision can arrive later and have a newer local id.
	latest := post(note("03", "alice", "newer", "older"), "", http.StatusCreated)
	post(note("03", "alice", "older", ""), "no-header", http.StatusCreated)
	post(note("03", "alice", "after-import", "newer"), latest.Comment, http.StatusCreated)

	legacy := post("<h3>每日进展 · 2026-12-04</h3><p>Before markers</p>", "no-header", http.StatusCreated) //nolint:gosmopolitan
	post(note("04", testuser1.Username, "wrong-base", ""), "", http.StatusConflict)
	post(note("04", testuser1.Username, "first-marked", ""), legacy.Comment, http.StatusCreated)
	post("<p>Ordinary comment</p>", "irrelevant", http.StatusCreated)

	// Sync can insert a lower-clock sibling after the editor already read
	// the primary version. Only a save naming both live heads may absorb them.
	post(note("05", "alice", "base", ""), "no-header", http.StatusCreated)
	post(note("05", "alice", "branch-a", "base"), "no-header", http.StatusCreated)
	branch := post(note("05", "alice", "branch-b", "base"), "no-header", http.StatusCreated)
	post(note("05", "alice", "incomplete", "branch-b"), branch.Comment, http.StatusConflict)
	joined := post(note("05", "alice", "combined", "branch-a,branch-b,base"), branch.Comment, http.StatusCreated)
	post(note("05", "alice", "after-combined", "combined"), joined.Comment, http.StatusCreated)
}

// Two windows can both read an empty list, or edit different items based on
// the same revision. A losing write must be retried against the current list.
func TestTaskTraceOutstandingConcurrentSaves(t *testing.T) {
	e, err := setupTestEnv()
	require.NoError(t, err)
	token := humaTokenFor(t, &testuser1)
	const path = "/api/v2/tasks/1/comments"
	list := func(items string) string {
		return "<h3 data-tasktrace-comment-type=\"outstanding\">Outstanding</h3>\r\n<ul>" + items + "</ul>"
	}
	const a = `<li data-id="a" data-priority="5">A &amp; B<aside data-tasktrace-outstanding-note="true" hidden>笔记<img src="/api/v2/tasks/1/attachments/23"></aside></li>` //nolint:gosmopolitan
	const b = `<li data-id="b">Added by the second window</li>`
	const c = `<li data-id="c">New after the second read</li>`
	payload := func(comment string) string {
		raw, marshalErr := json.Marshal(map[string]string{"comment": comment})
		require.NoError(t, marshalErr)
		return string(raw)
	}
	first := undoRequest(t, e, http.MethodPost, path, payload(list(a)), token, uuid.NewString(), true)
	require.Equal(t, http.StatusCreated, first.Code, first.Body.String())
	var saved models.TaskComment
	require.NoError(t, json.Unmarshal(first.Body.Bytes(), &saved))
	itemPath := fmt.Sprintf("%s/%d", path, saved.ID)
	original := undoStatus(t, e, token)
	changed := undoRequest(t, e, http.MethodPost, path, payload(list(b)), token, uuid.NewString(), true)
	require.Equal(t, http.StatusConflict, changed.Code, changed.Body.String())
	require.Contains(t, changed.Body.String(), `"code":4097`)
	require.Equal(t, original, undoStatus(t, e, token))

	readCurrent := func() string {
		t.Helper()
		rec := humaRequest(t, e, http.MethodGet, path, "", token, "")
		require.Equal(t, http.StatusOK, rec.Code)
		var history struct{ Items []models.TaskComment }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &history))
		for _, item := range history.Items {
			if item.ID == saved.ID {
				return item.Comment
			}
		}
		t.Fatal("canonical checklist missing")
		return ""
	}
	write := func(method, previous, body string, expected int) {
		t.Helper()
		req := httptest.NewRequest(method, itemPath, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-TaskTrace-Undo", "1")
		req.Header.Set("X-TaskTrace-Undo-Group", uuid.NewString())
		if previous != "" {
			req.Header.Set("X-TaskTrace-Comment-SHA256", fmt.Sprintf("%x", sha256.Sum256([]byte(previous))))
		}
		res := httptest.NewRecorder()
		e.ServeHTTP(res, req)
		require.Equal(t, expected, res.Code, res.Body.String())
		if expected == http.StatusConflict {
			require.Contains(t, res.Body.String(), `"code":4097`)
		}
	}
	before := readCurrent()
	require.Equal(t, list(a), before)
	write(http.MethodPut, before, payload(list(a+b)), http.StatusOK)
	latest := undoStatus(t, e, token)
	require.Equal(t, original.Count+1, latest.Count)
	write(http.MethodPut, before, payload(list(a+b)), http.StatusOK) // Lost success receipt.
	write(http.MethodPut, before, payload(list(a+c)), http.StatusConflict)
	write(http.MethodDelete, before, "", http.StatusConflict)
	require.Equal(t, latest, undoStatus(t, e, token))
	require.Equal(t, list(a+b), readCurrent())
	write(http.MethodPut, readCurrent(), payload(list(a+b+c)), http.StatusOK)
	require.Equal(t, list(a+b+c), readCurrent())
	write(http.MethodPut, "", payload(list(a+c)), http.StatusOK) // Legacy client.
	require.Equal(t, list(a+c), readCurrent())
	write(http.MethodDelete, readCurrent(), "", http.StatusNoContent)

	// Old builds could leave invisible, empty lists. The first real addition
	// must still be accepted, and superseded rows must not absorb new edits.
	empty := undoRequest(t, e, http.MethodPost, path, payload(list("")), token, uuid.NewString(), true)
	require.Equal(t, http.StatusCreated, empty.Code, empty.Body.String())
	require.NoError(t, json.Unmarshal(empty.Body.Bytes(), &saved))
	itemPath = fmt.Sprintf("%s/%d", path, saved.ID)
	populated := undoRequest(t, e, http.MethodPost, path, payload(list(a)), token, uuid.NewString(), true)
	require.Equal(t, http.StatusCreated, populated.Code, populated.Body.String())
	write(http.MethodPut, list(""), payload(list(b)), http.StatusConflict)
	write(http.MethodDelete, list(""), "", http.StatusConflict)
}

func TestTaskTraceUndoHTTPAtomicGroup(t *testing.T) {
	e, err := setupTestEnv()
	require.NoError(t, err)
	token := humaTokenFor(t, &testuser1)
	group := uuid.NewString()
	for _, body := range []string{`{"title":"Tracked first"}`, `{"description":"Tracked second"}`} {
		changed := undoRequest(t, e, http.MethodPatch, "/api/v2/tasks/1", body, token, group, true)
		require.Equal(t, 200, changed.Code, changed.Body.String())
	}
	latest := undoStatus(t, e, token)
	require.Equal(t, 1, latest.Count)
	changed := undoRequest(t, e, http.MethodPatch, "/api/v2/tasks/1", `{"title":"Newer unrecorded title"}`, token, "", false)
	require.Equal(t, 200, changed.Code, changed.Body.String())
	// The newest entry can restore its description, but the older title conflicts.
	// The handler must roll back both that partial restore and any journal changes.
	undone := undoRequest(t, e, http.MethodPost, "/api/v2/tasktrace/undo", fmt.Sprintf(`{"id":%d}`, latest.ID), token, "", false)
	require.Equal(t, 409, undone.Code, undone.Body.String())
	assert.Equal(t, latest.ID, undoStatus(t, e, token).ID)
	after := undoRequest(t, e, http.MethodGet, "/api/v2/tasks/1", "", token, "", false)
	require.Equal(t, 200, after.Code, after.Body.String())
	var preserved models.Task
	require.NoError(t, json.Unmarshal(after.Body.Bytes(), &preserved))
	assert.Equal(t, "Newer unrecorded title", preserved.Title)
	assert.Equal(t, "Tracked second", preserved.Description)
}
func TestTaskTraceUndoHTTP(t *testing.T) {
	t.Run("opt-in patch grouping and reverse restore", func(t *testing.T) {
		e, err := setupTestEnv()
		require.NoError(t, err)
		token := humaTokenFor(t, &testuser1)
		group := uuid.NewString()
		before := undoRequest(t, e, http.MethodGet, "/api/v2/tasks/1", "", token, "", false)
		require.Equal(t, 200, before.Code)
		var original models.Task
		require.NoError(t, json.Unmarshal(before.Body.Bytes(), &original))
		changed := undoRequest(t, e, http.MethodPatch, "/api/v2/tasks/1", `{"title":"Undo title"}`, token, group, true)
		require.Equal(t, 200, changed.Code, changed.Body.String())
		first := undoStatus(t, e, token)
		require.Equal(t, 1, first.Count)
		require.Positive(t, first.ID)
		changed = undoRequest(t, e, http.MethodPatch, "/api/v2/tasks/1", `{"description":"Undo description"}`, token, group, true)
		require.Equal(t, 200, changed.Code, changed.Body.String())
		latest := undoStatus(t, e, token)
		require.Equal(t, 1, latest.Count)
		assert.Greater(t, latest.ID, first.ID)
		stale := undoRequest(t, e, http.MethodPost, "/api/v2/tasktrace/undo", fmt.Sprintf(`{"id":%d}`, first.ID), token, "", false)
		require.Equal(t, 409, stale.Code, stale.Body.String())
		undone := undoRequest(t, e, http.MethodPost, "/api/v2/tasktrace/undo", fmt.Sprintf(`{"id":%d}`, latest.ID), token, "", true)
		require.Equal(t, 201, undone.Code, undone.Body.String())
		assert.Zero(t, undoStatus(t, e, token).Count)
		after := undoRequest(t, e, http.MethodGet, "/api/v2/tasks/1", "", token, "", false)
		var restored models.Task
		require.NoError(t, json.Unmarshal(after.Body.Bytes(), &restored))
		assert.Equal(t, original.Title, restored.Title)
		assert.Equal(t, original.Description, restored.Description)
	})
	t.Run("disabled and unsupported writes do not record", func(t *testing.T) {
		e, err := setupTestEnv()
		require.NoError(t, err)
		token := humaTokenFor(t, &testuser1)
		changed := undoRequest(t, e, http.MethodPatch, "/api/v2/tasks/1", `{"title":"Unrecorded title"}`, token, "", false)
		require.Equal(t, 200, changed.Code, changed.Body.String())
		assert.Zero(t, undoStatus(t, e, token).Count)
		label := undoRequest(t, e, http.MethodPost, "/api/v2/labels", `{"title":"Not an undo model"}`, token, "", true)
		require.Equal(t, 201, label.Code, label.Body.String())
		assert.Zero(t, undoStatus(t, e, token).Count)
	})
	t.Run("conflicting edit preserves data and history", func(t *testing.T) {
		e, err := setupTestEnv()
		require.NoError(t, err)
		token := humaTokenFor(t, &testuser1)
		changed := undoRequest(t, e, http.MethodPatch, "/api/v2/tasks/1", `{"title":"Tracked title"}`, token, "", true)
		require.Equal(t, 200, changed.Code, changed.Body.String())
		latest := undoStatus(t, e, token)
		changed = undoRequest(t, e, http.MethodPatch, "/api/v2/tasks/1", `{"title":"Newer edit"}`, token, "", false)
		require.Equal(t, 200, changed.Code, changed.Body.String())
		rec := undoRequest(t, e, http.MethodPost, "/api/v2/tasktrace/undo", fmt.Sprintf(`{"id":%d}`, latest.ID), token, "", false)
		require.Equal(t, 409, rec.Code, rec.Body.String())
		assert.Equal(t, latest.ID, undoStatus(t, e, token).ID)
		after := undoRequest(t, e, http.MethodGet, "/api/v2/tasks/1", "", token, "", false)
		assert.Contains(t, after.Body.String(), "Newer edit")
	})
	t.Run("another user cannot read or undo entries", func(t *testing.T) {
		e, err := setupTestEnv()
		require.NoError(t, err)
		owner := humaTokenFor(t, &testuser1)
		other := humaTokenFor(t, &testuser2)
		rec := undoRequest(t, e, http.MethodPatch, "/api/v2/tasks/1", `{"priority":5}`, owner, "", true)
		require.Equal(t, 200, rec.Code, rec.Body.String())
		latest := undoStatus(t, e, owner)
		require.Positive(t, latest.ID)
		assert.Zero(t, undoStatus(t, e, other).ID)
		rec = undoRequest(t, e, http.MethodPost, "/api/v2/tasktrace/undo", fmt.Sprintf(`{"id":%d}`, latest.ID), other, "", false)
		require.Equal(t, 409, rec.Code, rec.Body.String())
		assert.Equal(t, latest.ID, undoStatus(t, e, owner).ID)
		rec = undoRequest(t, e, http.MethodPatch, "/api/v2/tasks/1", `{"priority":9}`, other, "", true)
		require.Equal(t, 403, rec.Code, rec.Body.String())
		assert.Zero(t, undoStatus(t, e, other).Count)
	})
}

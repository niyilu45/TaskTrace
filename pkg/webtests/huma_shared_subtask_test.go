// SPDX-License-Identifier: AGPL-3.0-or-later

package webtests

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/models"
	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/require"
	"xorm.io/builder"
)

func TestHumaSharedTaskAtomicSubtaskCreation(t *testing.T) {
	e, err := setupTestEnv()
	require.NoError(t, err)
	data, repository := t.TempDir(), t.TempDir()
	t.Setenv("TASKTRACE_DATA_ROOT", data)
	t.Setenv("TASKTRACE_TEAM_ROOT", repository)
	binding := models.TaskTraceTeamBinding{Repository: repository, ShareID: "atomic-child-http", Owner: "user2", Members: []string{"user1", "user2"}, RootTaskID: 1, ProjectID: 1, NodeTasks: map[string]int64{"root": 1}}
	write := func(path string, value interface{}) {
		encoded, marshalErr := json.Marshal(value)
		require.NoError(t, marshalErr)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, encoded, 0o600))
	}
	write(filepath.Join(data, "team-sync.json"), map[string]interface{}{"schema": 1, "device_id": "recipient", "bindings": []models.TaskTraceTeamBinding{binding}})
	manifest := models.TaskTraceTeamManifest{Schema: 1, ShareID: binding.ShareID, RootNode: "root", Owner: binding.Owner, Members: binding.Members,
		Permissions: map[string][]models.TaskTraceTeamMemberPermission{"root": {
			{Username: "user2", Owner: true, Read: true, Write: true}, {Username: "user1", Read: true},
		}}}
	manifestPath := filepath.Join(repository, "tasks", binding.ShareID, "manifest.json")
	write(manifestPath, manifest)
	token := humaTokenFor(t, &testuser1)
	assertMissing := func(title string) {
		s := db.NewSession()
		defer s.Close()
		count, countErr := s.Where("title = ?", title).Count(&models.Task{})
		require.NoError(t, countErr)
		require.Zero(t, count)
	}
	rec := humaRequest(t, e, http.MethodPost, "/api/v2/projects/1/tasks", `{"title":"Read-only child","parent_task_id":1}`, token, "")
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assertMissing("Read-only child")
	manifest.Permissions["root"][1].Write = true
	write(manifestPath, manifest)
	memberKey := uuid.NewString()
	memberBody := `{"title":"Receiving member child","parent_task_id":1}`
	rec = postKeyedTask(e, token, memberKey, memberBody)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var child models.Task
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &child))
	require.Positive(t, child.ID)
	s := db.NewSession()
	count, err := s.Where("task_id = ? AND other_task_id = ? AND relation_kind = ?", 1, child.ID, models.RelationKindSubtask).Count(&models.TaskRelation{})
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	count, err = s.Where("task_id = ? AND other_task_id = ? AND relation_kind = ?", child.ID, 1, models.RelationKindParenttask).Count(&models.TaskRelation{})
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	require.NoError(t, s.Close())
	for level := 3; level <= models.MaxTaskHierarchyDepth; level++ {
		body := fmt.Sprintf(`{"title":"Nested child %d","parent_task_id":%d}`, level, child.ID)
		rec = humaRequest(t, e, http.MethodPost, "/api/v2/projects/1/tasks", body, token, "")
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &child))
	}
	body := fmt.Sprintf(`{"title":"Too deep child","parent_task_id":%d}`, child.ID)
	rec = humaRequest(t, e, http.MethodPost, "/api/v2/projects/1/tasks", body, token, "")
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assertMissing("Too deep child")
	rec = humaRequest(t, e, http.MethodPost, "/api/v2/projects/1/tasks", `{"title":"Foreign parent child","parent_task_id":14}`, token, "")
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assertMissing("Foreign parent child")

	manifest.Permissions["root"][1].Write = false
	write(manifestPath, manifest)
	rec = postKeyedTask(e, token, memberKey, memberBody)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

func postKeyedTask(e *echo.Echo, token, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v2/projects/1/tasks", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	req.Header.Set("X-TaskTrace-Undo", "1")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func TestHumaTaskCreateRetry(t *testing.T) {
	e, err := setupTestEnv()
	require.NoError(t, err)
	token := humaTokenFor(t, &testuser1)
	key := uuid.NewString()
	body := `{"title":"Idempotent child","parent_task_id":1}`

	// Exercise the ambiguous-outcome retry with overlapping requests. The
	// compact and hyphenated UUID spellings must identify the same operation.
	responses := make(chan *httptest.ResponseRecorder, 2)
	go func() { responses <- postKeyedTask(e, token, key, body) }()
	go func() { responses <- postKeyedTask(e, token, strings.ReplaceAll(key, "-", ""), body) }()
	first, replay := <-responses, <-responses
	// The shared-cache SQLite test database may return SQLITE_LOCKED
	// immediately for an overlapping writer. The retry is safe either way.
	if first.Code == http.StatusServiceUnavailable {
		first, replay = replay, first
	}
	if replay.Code == http.StatusServiceUnavailable {
		replay = postKeyedTask(e, token, key, body)
	}
	require.Equal(t, http.StatusCreated, first.Code, first.Body.String())
	require.Equal(t, http.StatusCreated, replay.Code, replay.Body.String())
	var child, duplicate models.Task
	require.NoError(t, json.Unmarshal(first.Body.Bytes(), &child))
	require.NoError(t, json.Unmarshal(replay.Body.Bytes(), &duplicate))
	require.Positive(t, child.ID)
	require.Equal(t, child.ID, duplicate.ID)
	require.EqualValues(t, 1, duplicate.ParentTaskID)
	require.Equal(t, 1, undoStatus(t, e, token).Count)

	db.AssertCount(t, "tasks", builder.Eq{"title": "Idempotent child"}, 1)
	db.AssertCount(t, "task_relations", builder.Eq{
		"task_id": 1, "other_task_id": child.ID, "relation_kind": models.RelationKindSubtask,
	}, 1)
	db.AssertCount(t, "task_relations", builder.Eq{
		"task_id": child.ID, "other_task_id": 1, "relation_kind": models.RelationKindParenttask,
	}, 1)

	wrongBody := postKeyedTask(e, token, key, `{"title":"Different title","parent_task_id":1}`)
	require.Equal(t, http.StatusConflict, wrongBody.Code, wrongBody.Body.String())

	invalidKey := postKeyedTask(e, token, "truncated-uuid", body)
	require.Equal(t, http.StatusBadRequest, invalidKey.Code, invalidKey.Body.String())

	// A new key still creates a new task even with the same title and parent.
	another := postKeyedTask(e, token, uuid.NewString(), body)
	require.Equal(t, http.StatusCreated, another.Code, another.Body.String())
	db.AssertCount(t, "tasks", builder.Eq{"title": "Idempotent child"}, 2)

	deleted := humaRequest(t, e, http.MethodDelete, fmt.Sprintf("/api/v2/tasks/%d", child.ID), "", token, "")
	require.Equal(t, http.StatusNoContent, deleted.Code, deleted.Body.String())
	replay = postKeyedTask(e, token, key, body)
	require.Equal(t, http.StatusConflict, replay.Code, replay.Body.String())
	active := db.NewReadSession()
	count, err := active.Where(builder.Eq{"title": "Idempotent child"}).Count(&models.Task{})
	require.NoError(t, active.Close())
	require.NoError(t, err)
	require.EqualValues(t, 1, count)

	// Bulk hierarchy entry also needs to recover a committed top-level task.
	const rootBody = `{"title":"Idempotent root"}`
	rootKey := uuid.NewString()
	root := postKeyedTask(e, token, rootKey, rootBody)
	replayedRoot := postKeyedTask(e, token, rootKey, rootBody)
	require.Equal(t, http.StatusCreated, root.Code, root.Body.String())
	require.Equal(t, http.StatusCreated, replayedRoot.Code, replayedRoot.Body.String())
	var rootTask, sameRoot models.Task
	require.NoError(t, json.Unmarshal(root.Body.Bytes(), &rootTask))
	require.NoError(t, json.Unmarshal(replayedRoot.Body.Bytes(), &sameRoot))
	require.Equal(t, rootTask.ID, sameRoot.ID)
	db.AssertCount(t, "tasks", builder.Eq{"title": "Idempotent root"}, 1)
}

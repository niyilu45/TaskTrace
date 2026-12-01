// SPDX-License-Identifier: AGPL-3.0-or-later

package webtests

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/models"
	"github.com/stretchr/testify/require"
)

func TestHumaSharedOutstandingWithoutDailyProgress(t *testing.T) {
	e, err := setupTestEnv()
	require.NoError(t, err)
	data, repository := t.TempDir(), t.TempDir()
	t.Setenv("TASKTRACE_DATA_ROOT", data)
	t.Setenv("TASKTRACE_TEAM_ROOT", repository)
	binding := models.TaskTraceTeamBinding{Repository: repository, ShareID: "shared-outstanding-http", Owner: "user2", Members: []string{"user1", "user2"}, RootTaskID: 1, ProjectID: 1, NodeTasks: map[string]int64{"root": 1}}
	write := func(path string, value any) {
		encoded, encodeErr := json.Marshal(value)
		require.NoError(t, encodeErr)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, encoded, 0o600))
	}
	write(filepath.Join(data, "team-sync.json"), map[string]any{"schema": 1, "device_id": "recipient", "bindings": []models.TaskTraceTeamBinding{binding}})
	manifest := models.TaskTraceTeamManifest{Schema: 1, ShareID: binding.ShareID, RootNode: "root", Owner: binding.Owner, Members: binding.Members,
		Permissions: map[string][]models.TaskTraceTeamMemberPermission{"root": {
			{Username: "user2", Owner: true, Read: true, Write: true}, {Username: "user1", Read: true, Write: true},
		}}}
	manifestPath := filepath.Join(repository, "tasks", binding.ShareID, "manifest.json")
	write(manifestPath, manifest)
	s := db.NewSession()
	_, err = s.Where("task_id = ?", 1).Delete(&models.TaskComment{})
	require.NoError(t, err)
	require.NoError(t, s.Commit())
	require.NoError(t, s.Close())
	token := humaTokenFor(t, &testuser1)
	body := `<h3 data-tasktrace-comment-type="outstanding">TaskTrace outstanding</h3><ul><li data-id="one" data-priority="7"><p>First member item</p><aside data-tasktrace-outstanding-note="true" hidden><p>Member note</p></aside></li></ul>`
	payload, err := json.Marshal(map[string]string{"comment": body})
	require.NoError(t, err)
	rec := humaRequest(t, e, http.MethodPost, "/api/v2/tasks/1/comments", string(payload), token, "")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var saved models.TaskComment
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &saved))
	require.Positive(t, saved.ID)
	rec = humaRequest(t, e, http.MethodGet, "/api/v2/tasks/1/comments?order_by=desc", "", token, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "First member item")
	require.Contains(t, rec.Body.String(), "Member note")
	require.NotContains(t, rec.Body.String(), "每日进展")

	// The shared list may belong to a remote author; its task writer can still add an item.
	s = db.NewSession()
	_, err = s.ID(saved.ID).Cols("author_id").Update(&models.TaskComment{AuthorID: 2})
	require.NoError(t, err)
	require.NoError(t, s.Commit())
	require.NoError(t, s.Close())
	updated := body[:len(body)-5] + `<li data-id="two" data-priority="2">Second member item</li></ul>`
	payload, err = json.Marshal(map[string]string{"comment": updated})
	require.NoError(t, err)
	endpoint := fmt.Sprintf("/api/v2/tasks/1/comments/%d", saved.ID)
	rec = humaRequest(t, e, http.MethodPut, endpoint, string(payload), token, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = humaRequest(t, e, http.MethodGet, "/api/v2/tasks/1/comments", "", token, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "First member item")
	require.Contains(t, rec.Body.String(), "Second member item")

	manifest.Permissions["root"][1].Write = false
	write(manifestPath, manifest)
	rec = humaRequest(t, e, http.MethodPut, endpoint, string(payload), token, "")
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = humaRequest(t, e, http.MethodPost, "/api/v2/tasks/1/comments", string(payload), token, "")
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

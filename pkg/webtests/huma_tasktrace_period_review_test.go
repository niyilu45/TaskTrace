// SPDX-License-Identifier: AGPL-3.0-or-later
package webtests

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"code.vikunja.io/api/pkg/db"

	"code.vikunja.io/api/pkg/models"
	"github.com/stretchr/testify/require"
)

func TestHumaTaskTracePeriodReview(t *testing.T) {
	e, err := setupTestEnv()
	require.NoError(t, err)
	token := humaTokenFor(t, &testuser1)
	query := "?projects=1&from=2026-10-10T00:00:00%2B08:00&until=2026-10-17T00:00:00%2B08:00"
	for _, sample := range []struct {
		query, token string
		status       int
	}{{query, token, 200}, {query, "", 401}, {"?projects=2&from=2026-10-10T00:00:00Z&until=2026-10-17T00:00:00Z", token, 403}, {"?projects=1&from=invalid&until=invalid", token, 422}, {"?projects=1&from=2026-10-17T00:00:00Z&until=2026-10-10T00:00:00Z", token, 400}} {
		rec := humaRequest(t, e, http.MethodGet, "/api/v2/tasktrace/review"+sample.query, "", sample.token, "")
		require.Equal(t, sample.status, rec.Code, rec.Body.String())
		if rec.Code == 200 {
			var result models.TaskTracePeriodReview
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
			require.NotEmpty(t, result.Markdown)
		}
	}
}

//nolint:gosmopolitan // Saved documents and report output use the user's Chinese labels.
func TestHumaTaskTracePeriodReviewDisplayOptions(t *testing.T) {
	e, err := setupTestEnv()
	require.NoError(t, err)
	t.Setenv("TASKTRACE_DATA_ROOT", t.TempDir())
	token := humaTokenFor(t, &testuser1)
	from := time.Date(2026, 10, 10, 0, 0, 0, 0, time.FixedZone("local", 8*3600))
	s := db.NewSession()
	defer s.Close()
	task := &models.Task{Title: "Display options target", ProjectID: 1}
	require.NoError(t, task.Create(s, &testuser1))
	for _, body := range []string{
		`<h3>每日进展 · 2026-10-09</h3><p>Content with time 16:45 retained</p>`,
		`<h3 data-tasktrace-comment-type="outstanding">list</h3><ul><li data-id="item"><p>Visible item</p><aside data-tasktrace-outstanding-note="true" hidden><p>Private note</p><img src="data:image/png;base64,iVBORw0KGgo="></aside></li></ul>`,
	} {
		_, err := s.NoAutoTime().Insert(&models.TaskComment{TaskID: task.ID, AuthorID: 1, Comment: body, Created: from.Add(2*time.Hour + 13*time.Minute), Updated: from.Add(2*time.Hour + 13*time.Minute)})
		require.NoError(t, err)
	}
	require.NoError(t, s.Commit())
	require.NoError(t, s.Close())
	query := "?projects=1&from=2026-10-10T00:00:00%2B08:00&until=2026-10-17T00:00:00%2B08:00"
	for _, sample := range []struct {
		flags               string
		hideTime, hideNotes bool
	}{
		{},
		{flags: "&hide_save_time=true", hideTime: true},
		{flags: "&hide_outstanding_notes=true", hideNotes: true},
		{flags: "&hide_save_time=true&hide_outstanding_notes=true", hideTime: true, hideNotes: true},
		{flags: "&hide_save_time=false&hide_outstanding_notes=false"},
	} {
		rec := humaRequest(t, e, http.MethodGet, "/api/v2/tasktrace/review"+query+sample.flags, "", token, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var result models.TaskTracePeriodReview
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
		require.Equal(t, 1, result.TaskCount)
		row := result.Projects[0].Tasks[0]
		for _, output := range []string{row.Progress, result.Markdown} {
			require.Contains(t, output, "Content with time 16:45 retained")
			if sample.hideTime {
				require.Contains(t, output, "保存日期：2026-10-10")
				require.NotContains(t, output, "02:13")
			} else {
				require.Contains(t, output, "保存时间：2026-10-10 02:13")
			}
		}
		for _, output := range []string{row.Outstanding, result.Markdown} {
			require.Contains(t, output, "Visible item")
			if sample.hideNotes {
				require.NotContains(t, output, "Private note")
				require.NotContains(t, output, "data:image/png")
			} else {
				require.Contains(t, output, "Private note")
				require.Contains(t, output, "data:image/png")
			}
		}
	}
}

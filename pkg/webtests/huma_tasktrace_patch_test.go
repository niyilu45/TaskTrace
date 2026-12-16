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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/models"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/require"
	"xorm.io/xorm/schemas"
)

func TestTaskTraceAtomicPatch(t *testing.T) {
	e, err := setupTestEnv()
	require.NoError(t, err)
	if db.Type() != schemas.SQLITE {
		t.Skip("SQLite task writer reservation")
	}
	engine, err := db.CreateTestEngine()
	require.NoError(t, err)
	limit := engine.DB().Stats().MaxOpenConnections
	engine.SetMaxOpenConns(1)
	t.Cleanup(func() { engine.SetMaxOpenConns(limit) })
	token := humaTokenFor(t, &testuser1)
	const path = "/api/v2/tasks/1"

	// Commit another writer's edit after Huma has run 'test' but before
	// its internal PUT. Keep the timestamp identical to the GET on purpose.
	var inject string
	puts := 0
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			r := c.Request()
			if r.Method == http.MethodPut && r.URL.Path == path {
				puts++
				if inject != "" {
					count, updateErr := engine.ID(1).NoAutoTime().Cols("title").Update(&models.Task{Title: inject})
					require.NoError(t, updateErr)
					require.EqualValues(t, 1, count)
					inject = ""
				}
			}
			return next(c)
		}
	})
	read := func() models.Task {
		get := humaRequest(t, e, http.MethodGet, path, "", token, "")
		require.Equal(t, http.StatusOK, get.Code, get.Body.String())
		var task models.Task
		require.NoError(t, json.Unmarshal(get.Body.Bytes(), &task))
		return task
	}

	inject = "new title"
	rec := humaRequest(t, e, http.MethodPatch, path+"?expand=comments", `{"description":"new description"}`, token, "application/merge-patch+json")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, 2, puts)
	task := read()
	require.Equal(t, "new title", task.Title)
	require.Equal(t, "new description", task.Description)

	inject = "competing title"
	puts = 0
	rec = humaRequest(t, e, http.MethodPatch, path, `[{"op":"test","path":"/title","value":"new title"},{"op":"replace","path":"/description","value":"should not apply"}]`, token, "application/json-patch+json")
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
	require.Equal(t, 1, puts)
	task = read()
	require.Equal(t, "competing title", task.Title)
	require.Equal(t, "new description", task.Description)

	inject = "conditional change"
	puts = 0
	req := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(`{"description":"conditional"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/merge-patch+json")
	req.Header.Set("If-Match", humaRequest(t, e, http.MethodGet, path, "", token, "").Header().Get("ETag"))
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusPreconditionFailed, rec.Code, rec.Body.String())
	require.Equal(t, 1, puts)
	task = read()
	require.Equal(t, "conditional change", task.Title)
	require.Equal(t, "new description", task.Description)
}

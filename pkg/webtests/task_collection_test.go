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
	"net/url"
	"slices"
	"testing"

	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/web/handler"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Only inspect the sort keys and IDs. Other fields and JSON key order are
// unrelated to the order in which the collection returns tasks.
func assertTaskCollectionOrder(t *testing.T, h *webHandlerTest, params map[string]string, priorityTail []int64) {
	t.Helper()
	type row struct {
		ID       int64  `json:"id"`
		Priority int64  `json:"priority"`
		DueDate  string `json:"due_date"`
	}
	read := func(t *testing.T, query url.Values) []row {
		t.Helper()
		rec, err := h.testReadAllWithUser(query, params)
		require.NoError(t, err)
		var tasks []row
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &tasks))
		require.NotEmpty(t, tasks)
		return tasks
	}

	for _, order := range []string{"", "asc", "desc"} {
		suffix := ""
		query := url.Values{}
		if order != "" {
			query.Set("order_by", order)
			suffix = " " + order
		}
		t.Run("by priority"+suffix, func(t *testing.T) {
			query.Set("sort_by", "priority")
			tasks := read(t, query)
			require.GreaterOrEqual(t, len(tasks), 2+len(priorityTail))
			first := []row{{ID: 4, Priority: 1}, {ID: 3, Priority: 100}}
			if order == "desc" {
				slices.Reverse(first)
			}
			for i, want := range first {
				assert.Equal(t, want.ID, tasks[i].ID)
				assert.Equal(t, want.Priority, tasks[i].Priority)
			}
			// Unset priorities go last, with ties ordered by ID.
			for i, id := range priorityTail {
				task := tasks[len(tasks)-len(priorityTail)+i]
				assert.Equal(t, id, task.ID)
				assert.Zero(t, task.Priority)
			}
		})
		name := "by due_date"
		if order != "" {
			name = "by duedate" + suffix
		}
		t.Run(name, func(t *testing.T) {
			query.Set("sort_by", "due_date")
			tasks := read(t, query)
			dates := []row{
				{ID: 6, DueDate: "2018-11-30T22:25:24Z"},
				{ID: 5, DueDate: "2018-12-01T03:58:44Z"},
				{ID: 28, DueDate: "2018-12-02T22:25:24Z"},
			}
			require.GreaterOrEqual(t, len(tasks), len(dates))
			if order == "desc" {
				slices.Reverse(dates)
			}
			for i, want := range dates {
				assert.Equal(t, want.ID, tasks[i].ID)
				assert.Equal(t, want.DueDate, tasks[i].DueDate)
			}
		})
	}
	t.Run("invalid parameter", func(t *testing.T) {
		// An unknown parameter must leave the default ordering intact.
		assert.Equal(t, read(t, nil), read(t, url.Values{"sort": []string{"loremipsum"}}))
	})
}

func TestTaskCollection(t *testing.T) {
	testHandler := webHandlerTest{
		user: &testuser1,
		strFunc: func() handler.CObject {
			return &models.TaskCollection{}
		},
		t: t,
	}
	t.Run("ReadAll on project", func(t *testing.T) {

		urlParams := map[string]string{"project": "1"}

		t.Run("Normal", func(t *testing.T) {
			rec, err := testHandler.testReadAllWithUser(nil, urlParams)
			require.NoError(t, err)
			// Not using assert.Equal to avoid having the tests break every time we add new fixtures
			assert.Contains(t, rec.Body.String(), `task #1`)
			assert.Contains(t, rec.Body.String(), `task #2 `)
			assert.Contains(t, rec.Body.String(), `task #3 `)
			assert.Contains(t, rec.Body.String(), `task #4 `)
			assert.Contains(t, rec.Body.String(), `task #5 `)
			assert.Contains(t, rec.Body.String(), `task #6 `)
			assert.Contains(t, rec.Body.String(), `task #7 `)
			assert.Contains(t, rec.Body.String(), `task #8 `)
			assert.Contains(t, rec.Body.String(), `task #9 `)
			assert.Contains(t, rec.Body.String(), `task #10`)
			assert.Contains(t, rec.Body.String(), `task #11`)
			assert.Contains(t, rec.Body.String(), `task #12`)
			assert.NotContains(t, rec.Body.String(), `task #13`)
			assert.NotContains(t, rec.Body.String(), `task #14`)
			assert.NotContains(t, rec.Body.String(), `task #15`) // Shared via team readonly
			assert.NotContains(t, rec.Body.String(), `task #16`) // Shared via team write
			assert.NotContains(t, rec.Body.String(), `task #17`) // Shared via team admin
			assert.NotContains(t, rec.Body.String(), `task #18`) // Shared via user readonly
			assert.NotContains(t, rec.Body.String(), `task #19`) // Shared via user write
			assert.NotContains(t, rec.Body.String(), `task #20`) // Shared via user admin
			assert.NotContains(t, rec.Body.String(), `task #21`) // Shared via namespace team readonly
			assert.NotContains(t, rec.Body.String(), `task #22`) // Shared via namespace team write
			assert.NotContains(t, rec.Body.String(), `task #23`) // Shared via namespace team admin
			assert.NotContains(t, rec.Body.String(), `task #24`) // Shared via namespace user readonly
			assert.NotContains(t, rec.Body.String(), `task #25`) // Shared via namespace user write
			assert.NotContains(t, rec.Body.String(), `task #26`) // Shared via namespace user admin
			assert.Contains(t, rec.Body.String(), `task #27`)
			assert.Contains(t, rec.Body.String(), `task #28`)
			assert.NotContains(t, rec.Body.String(), `task #32`)
		})
		t.Run("Search", func(t *testing.T) {
			rec, err := testHandler.testReadAllWithUser(url.Values{"s": []string{"unique"}}, urlParams)
			require.NoError(t, err)
			assert.NotContains(t, rec.Body.String(), `task #1`)
			assert.NotContains(t, rec.Body.String(), `task #2 `)
			assert.NotContains(t, rec.Body.String(), `task #3 `)
			assert.NotContains(t, rec.Body.String(), `task #4 `)
			assert.NotContains(t, rec.Body.String(), `task #5 `)
			assert.Contains(t, rec.Body.String(), `task #6 `)
			assert.NotContains(t, rec.Body.String(), `task #7 `)
			assert.NotContains(t, rec.Body.String(), `task #8 `)
			assert.NotContains(t, rec.Body.String(), `task #9 `)
			assert.NotContains(t, rec.Body.String(), `task #10`)
			assert.NotContains(t, rec.Body.String(), `task #11`)
			assert.NotContains(t, rec.Body.String(), `task #12`)
			assert.NotContains(t, rec.Body.String(), `task #13`)
			assert.NotContains(t, rec.Body.String(), `task #14`)
		})
		t.Run("Search case insensitive", func(t *testing.T) {
			rec, err := testHandler.testReadAllWithUser(url.Values{"s": []string{"uNIQue"}}, urlParams)
			require.NoError(t, err)
			assert.NotContains(t, rec.Body.String(), `task #1`)
			assert.NotContains(t, rec.Body.String(), `task #2 `)
			assert.NotContains(t, rec.Body.String(), `task #3 `)
			assert.NotContains(t, rec.Body.String(), `task #4 `)
			assert.NotContains(t, rec.Body.String(), `task #5 `)
			assert.Contains(t, rec.Body.String(), `task #6 `)
			assert.NotContains(t, rec.Body.String(), `task #7 `)
			assert.NotContains(t, rec.Body.String(), `task #8 `)
			assert.NotContains(t, rec.Body.String(), `task #9 `)
			assert.NotContains(t, rec.Body.String(), `task #10`)
			assert.NotContains(t, rec.Body.String(), `task #11`)
			assert.NotContains(t, rec.Body.String(), `task #12`)
			assert.NotContains(t, rec.Body.String(), `task #13`)
			assert.NotContains(t, rec.Body.String(), `task #14`)
		})
		t.Run("Search prefix match", func(t *testing.T) {
			// Issue #2346: searching "landing" should match "Landingpages update"
			rec, err := testHandler.testReadAllWithUser(url.Values{"s": []string{"landing"}}, urlParams)
			require.NoError(t, err)
			assert.Contains(t, rec.Body.String(), `Landingpages update`)
			assert.NotContains(t, rec.Body.String(), `task #1`)
		})
		t.Run("Search prefix match case insensitive", func(t *testing.T) {
			rec, err := testHandler.testReadAllWithUser(url.Values{"s": []string{"LANDING"}}, urlParams)
			require.NoError(t, err)
			assert.Contains(t, rec.Body.String(), `Landingpages update`)
		})
		t.Run("Search prefix match in description", func(t *testing.T) {
			rec, err := testHandler.testReadAllWithUser(url.Values{"s": []string{"branding"}}, urlParams)
			require.NoError(t, err)
			assert.Contains(t, rec.Body.String(), `Landingpages update`)
		})
		t.Run("Sort Order", func(t *testing.T) {
			assertTaskCollectionOrder(t, &testHandler, urlParams, []int64{33, 47, 48})
			t.Run("invalid sort parameter", func(t *testing.T) {
				_, err := testHandler.testReadAllWithUser(url.Values{"sort_by": []string{"loremipsum"}}, urlParams)
				require.Error(t, err)
				assertHandlerErrorCode(t, err, models.ErrCodeInvalidTaskField)
			})
			t.Run("invalid sort order", func(t *testing.T) {
				_, err := testHandler.testReadAllWithUser(url.Values{"sort_by": []string{"id"}, "order_by": []string{"loremipsum"}}, urlParams)
				require.Error(t, err)
				assertHandlerErrorCode(t, err, models.ErrCodeInvalidSortOrder)
			})
		})
		t.Run("Filter", func(t *testing.T) {
			t.Run("Date range", func(t *testing.T) {
				t.Run("start and end date", func(t *testing.T) {
					rec, err := testHandler.testReadAllWithUser(
						url.Values{
							"filter": []string{"start_date > '2018-12-11T03:46:40+00:00' || end_date < '2018-12-13T11:20:01+00:00' || due_date > '2018-11-29T14:00:00+00:00'"},
						},
						urlParams,
					)
					require.NoError(t, err)
					assert.NotContains(t, rec.Body.String(), `task #1`)
					assert.NotContains(t, rec.Body.String(), `task #2 `)
					assert.NotContains(t, rec.Body.String(), `task #3 `)
					assert.NotContains(t, rec.Body.String(), `task #4 `)
					assert.Contains(t, rec.Body.String(), `task #5 `)
					assert.Contains(t, rec.Body.String(), `task #6 `)
					assert.Contains(t, rec.Body.String(), `task #7 `)
					assert.Contains(t, rec.Body.String(), `task #8 `)
					assert.Contains(t, rec.Body.String(), `task #9 `)
					assert.NotContains(t, rec.Body.String(), `task #10`)
					assert.NotContains(t, rec.Body.String(), `task #11`)
					assert.NotContains(t, rec.Body.String(), `task #12`)
					assert.NotContains(t, rec.Body.String(), `task #13`)
					assert.NotContains(t, rec.Body.String(), `task #14`)
				})
				t.Run("start date only", func(t *testing.T) {
					rec, err := testHandler.testReadAllWithUser(
						url.Values{
							"filter": []string{"start_date > '2018-10-20T01:46:40+00:00'"},
						},
						urlParams,
					)
					require.NoError(t, err)
					assert.NotContains(t, rec.Body.String(), `task #1`)
					assert.NotContains(t, rec.Body.String(), `task #2 `)
					assert.NotContains(t, rec.Body.String(), `task #3 `)
					assert.NotContains(t, rec.Body.String(), `task #4 `)
					assert.NotContains(t, rec.Body.String(), `task #5 `)
					assert.NotContains(t, rec.Body.String(), `task #6 `)
					assert.Contains(t, rec.Body.String(), `task #7 `)
					assert.NotContains(t, rec.Body.String(), `task #8 `)
					assert.Contains(t, rec.Body.String(), `task #9 `)
					assert.NotContains(t, rec.Body.String(), `task #10`)
					assert.NotContains(t, rec.Body.String(), `task #11`)
					assert.NotContains(t, rec.Body.String(), `task #12`)
					assert.NotContains(t, rec.Body.String(), `task #13`)
					assert.NotContains(t, rec.Body.String(), `task #14`)
				})
				t.Run("end date only", func(t *testing.T) {
					rec, err := testHandler.testReadAllWithUser(
						url.Values{
							"filter": []string{"end_date > '2018-12-13T11:20:01+00:00'"},
						},
						urlParams,
					)
					require.NoError(t, err)
					// If no start date but an end date is specified, this should be null
					// since we don't have any tasks in the fixtures with an end date >
					// the current date.
					assert.Equal(t, "[]\n", rec.Body.String())
				})
				t.Run("unix timestamps", func(t *testing.T) {
					rec, err := testHandler.testReadAllWithUser(
						url.Values{
							"filter": []string{"start_date > 1544500000 || end_date < 1513164001 || due_date > 1543500000"},
						},
						urlParams,
					)
					require.NoError(t, err)
					assert.NotContains(t, rec.Body.String(), `task #1`)
					assert.NotContains(t, rec.Body.String(), `task #2 `)
					assert.NotContains(t, rec.Body.String(), `task #3 `)
					assert.NotContains(t, rec.Body.String(), `task #4 `)
					assert.Contains(t, rec.Body.String(), `task #5 `)
					assert.Contains(t, rec.Body.String(), `task #6 `)
					assert.Contains(t, rec.Body.String(), `task #7 `)
					assert.NotContains(t, rec.Body.String(), `task #8 `)
					assert.Contains(t, rec.Body.String(), `task #9 `)
					assert.NotContains(t, rec.Body.String(), `task #10`)
					assert.NotContains(t, rec.Body.String(), `task #11`)
					assert.NotContains(t, rec.Body.String(), `task #12`)
					assert.NotContains(t, rec.Body.String(), `task #13`)
					assert.NotContains(t, rec.Body.String(), `task #14`)
				})
			})
			t.Run("invalid date", func(t *testing.T) {
				_, err := testHandler.testReadAllWithUser(
					url.Values{
						"filter": []string{"due_date > invalid"},
					},
					nil,
				)
				require.Error(t, err)
				assertHandlerErrorCode(t, err, models.ErrCodeInvalidTaskFilterValue)
			})
		})
		t.Run("saved filter", func(t *testing.T) {
			t.Run("date range", func(t *testing.T) {
				rec, err := testHandler.testReadAllWithUser(
					nil,
					map[string]string{"project": "-2"}, // Actually a saved filter - contains the same filter arguments as the start and end date filter from above
				)
				require.NoError(t, err)
				assert.NotContains(t, rec.Body.String(), `task #1`)
				assert.NotContains(t, rec.Body.String(), `task #2 `)
				assert.NotContains(t, rec.Body.String(), `task #3 `)
				assert.NotContains(t, rec.Body.String(), `task #4 `)
				assert.Contains(t, rec.Body.String(), `task #5 `)
				assert.Contains(t, rec.Body.String(), `task #6 `)
				assert.Contains(t, rec.Body.String(), `task #7 `)
				assert.Contains(t, rec.Body.String(), `task #8 `)
				assert.Contains(t, rec.Body.String(), `task #9 `)
				assert.NotContains(t, rec.Body.String(), `task #10`)
				assert.NotContains(t, rec.Body.String(), `task #11`)
				assert.NotContains(t, rec.Body.String(), `task #12`)
				assert.NotContains(t, rec.Body.String(), `task #13`)
				assert.NotContains(t, rec.Body.String(), `task #14`)
			})
		})
	})

	t.Run("ReadAll for all tasks", func(t *testing.T) {
		t.Run("Normal", func(t *testing.T) {
			rec, err := testHandler.testReadAllWithUser(nil, nil)
			require.NoError(t, err)
			// Not using assert.Equal to avoid having the tests break every time we add new fixtures
			assert.Contains(t, rec.Body.String(), `task #1`)
			assert.Contains(t, rec.Body.String(), `task #2 `)
			assert.Contains(t, rec.Body.String(), `task #3 `)
			assert.Contains(t, rec.Body.String(), `task #4 `)
			assert.Contains(t, rec.Body.String(), `task #5 `)
			assert.Contains(t, rec.Body.String(), `task #6 `)
			assert.Contains(t, rec.Body.String(), `task #7 `)
			assert.Contains(t, rec.Body.String(), `task #8 `)
			assert.Contains(t, rec.Body.String(), `task #9 `)
			assert.Contains(t, rec.Body.String(), `task #10`)
			assert.Contains(t, rec.Body.String(), `task #11`)
			assert.Contains(t, rec.Body.String(), `task #12`)
			assert.NotContains(t, rec.Body.String(), `task #13`)
			assert.NotContains(t, rec.Body.String(), `task #14`)
			assert.NotContains(t, rec.Body.String(), `task #13`)
			assert.NotContains(t, rec.Body.String(), `task #14`)
			assert.Contains(t, rec.Body.String(), `task #15`) // Shared via team readonly
			assert.Contains(t, rec.Body.String(), `task #16`) // Shared via team write
			assert.Contains(t, rec.Body.String(), `task #17`) // Shared via team admin
			assert.Contains(t, rec.Body.String(), `task #18`) // Shared via user readonly
			assert.Contains(t, rec.Body.String(), `task #19`) // Shared via user write
			assert.Contains(t, rec.Body.String(), `task #20`) // Shared via user admin
			assert.Contains(t, rec.Body.String(), `task #21`) // Shared via namespace team readonly
			assert.Contains(t, rec.Body.String(), `task #22`) // Shared via namespace team write
			assert.Contains(t, rec.Body.String(), `task #23`) // Shared via namespace team admin
			assert.Contains(t, rec.Body.String(), `task #24`) // Shared via namespace user readonly
			assert.Contains(t, rec.Body.String(), `task #25`) // Shared via namespace user write
			assert.Contains(t, rec.Body.String(), `task #26`) // Shared via namespace user admin
			// TODO: Add some cases where the user has access to the project, somhow shared
		})
		t.Run("Search", func(t *testing.T) {
			rec, err := testHandler.testReadAllWithUser(url.Values{"s": []string{"unique"}}, nil)
			require.NoError(t, err)
			assert.NotContains(t, rec.Body.String(), `task #1`)
			assert.NotContains(t, rec.Body.String(), `task #2 `)
			assert.NotContains(t, rec.Body.String(), `task #3 `)
			assert.NotContains(t, rec.Body.String(), `task #4 `)
			assert.NotContains(t, rec.Body.String(), `task #5 `)
			assert.Contains(t, rec.Body.String(), `task #6 `)
			assert.NotContains(t, rec.Body.String(), `task #7 `)
			assert.NotContains(t, rec.Body.String(), `task #8 `)
			assert.NotContains(t, rec.Body.String(), `task #9 `)
			assert.NotContains(t, rec.Body.String(), `task #10`)
			assert.NotContains(t, rec.Body.String(), `task #11`)
			assert.NotContains(t, rec.Body.String(), `task #12`)
			assert.NotContains(t, rec.Body.String(), `task #13`)
			assert.NotContains(t, rec.Body.String(), `task #14`)
		})
		t.Run("Search prefix match", func(t *testing.T) {
			rec, err := testHandler.testReadAllWithUser(url.Values{"s": []string{"landing"}}, nil)
			require.NoError(t, err)
			assert.Contains(t, rec.Body.String(), `Landingpages update`)
		})
		t.Run("Sort Order", func(t *testing.T) {
			assertTaskCollectionOrder(t, &testHandler, nil, []int64{33, 39, 47, 48})
		})
		t.Run("Filter", func(t *testing.T) {
			t.Run("Date range", func(t *testing.T) {
				t.Run("start and end date", func(t *testing.T) {
					rec, err := testHandler.testReadAllWithUser(
						url.Values{
							"filter": []string{"start_date > '2018-12-11T03:46:40+00:00' || end_date < '2018-12-13T11:20:01+00:00' || due_date > '2018-11-29T14:00:00+00:00'"},
						},
						nil,
					)
					require.NoError(t, err)
					assert.NotContains(t, rec.Body.String(), `task #1`)
					assert.NotContains(t, rec.Body.String(), `task #2 `)
					assert.NotContains(t, rec.Body.String(), `task #3 `)
					assert.NotContains(t, rec.Body.String(), `task #4 `)
					assert.Contains(t, rec.Body.String(), `task #5 `)
					assert.Contains(t, rec.Body.String(), `task #6 `)
					assert.Contains(t, rec.Body.String(), `task #7 `)
					assert.Contains(t, rec.Body.String(), `task #8 `)
					assert.Contains(t, rec.Body.String(), `task #9 `)
					assert.NotContains(t, rec.Body.String(), `task #10`)
					assert.NotContains(t, rec.Body.String(), `task #11`)
					assert.NotContains(t, rec.Body.String(), `task #12`)
					assert.NotContains(t, rec.Body.String(), `task #13`)
					assert.NotContains(t, rec.Body.String(), `task #14`)
				})
				t.Run("start date only", func(t *testing.T) {
					rec, err := testHandler.testReadAllWithUser(
						url.Values{
							"filter": []string{"start_date > '2018-10-20T01:46:40+00:00'"},
						},
						nil,
					)
					require.NoError(t, err)
					assert.NotContains(t, rec.Body.String(), `task #1`)
					assert.NotContains(t, rec.Body.String(), `task #2 `)
					assert.NotContains(t, rec.Body.String(), `task #3 `)
					assert.NotContains(t, rec.Body.String(), `task #4 `)
					assert.NotContains(t, rec.Body.String(), `task #5 `)
					assert.NotContains(t, rec.Body.String(), `task #6 `)
					assert.Contains(t, rec.Body.String(), `task #7 `)
					assert.NotContains(t, rec.Body.String(), `task #8 `)
					assert.Contains(t, rec.Body.String(), `task #9 `)
					assert.NotContains(t, rec.Body.String(), `task #10`)
					assert.NotContains(t, rec.Body.String(), `task #11`)
					assert.NotContains(t, rec.Body.String(), `task #12`)
					assert.NotContains(t, rec.Body.String(), `task #13`)
					assert.NotContains(t, rec.Body.String(), `task #14`)
				})
				t.Run("end date only", func(t *testing.T) {
					rec, err := testHandler.testReadAllWithUser(
						url.Values{
							"filter": []string{"end_date > '2018-12-13T11:20:01+00:00'"},
						},
						nil,
					)
					require.NoError(t, err)
					// If no start date but an end date is specified, this should be null
					// since we don't have any tasks in the fixtures with an end date >
					// the current date.
					assert.Equal(t, "[]\n", rec.Body.String())
				})
			})
			t.Run("invalid date", func(t *testing.T) {
				_, err := testHandler.testReadAllWithUser(
					url.Values{
						"filter": []string{"due_date > invalid"},
					},
					nil,
				)
				require.Error(t, err)
				assertHandlerErrorCode(t, err, models.ErrCodeInvalidTaskFilterValue)
			})
		})
	})

	t.Run("ReadAll for link share", func(t *testing.T) {
		linkShareHandler := webHandlerTest{
			linkShare: &models.LinkSharing{
				ID:          1,
				Hash:        "test", // must match pkg/db/fixtures/link_shares.yml id=1
				ProjectID:   1,
				Permission:  models.PermissionRead,
				SharingType: models.SharingTypeWithoutPassword,
				SharedByID:  1,
			},
			strFunc: func() handler.CObject {
				return &models.TaskCollection{}
			},
			t: t,
		}
		t.Run("own project and view", func(t *testing.T) {
			rec, err := linkShareHandler.testReadAllWithLinkShare(nil, map[string]string{"project": "1", "view": "4"})
			require.NoError(t, err)
			assert.Contains(t, rec.Body.String(), `testbucket1`)
			assert.Contains(t, rec.Body.String(), `task #1`)
		})
		t.Run("view of another project is not found", func(t *testing.T) {
			rec, err := linkShareHandler.testReadAllWithLinkShare(nil, map[string]string{"project": "2", "view": "8"})
			if rec != nil {
				assert.NotContains(t, rec.Body.String(), `testbucket4 - other project`)
			}
			require.Error(t, err)
			assertHandlerErrorCode(t, err, models.ErrCodeProjectViewDoesNotExist)
		})
	})
}

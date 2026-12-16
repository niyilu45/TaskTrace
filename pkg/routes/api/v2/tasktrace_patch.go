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

package apiv2

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"time"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/web"
	"code.vikunja.io/api/pkg/web/handler"

	"github.com/danielgtaylor/huma/v2"
	"github.com/labstack/echo/v5"
	"xorm.io/builder"
	"xorm.io/xorm"
)

type taskPatchKey struct{}

type taskPatchAttempt struct {
	base    []byte
	expand  []models.TaskCollectionExpandable
	full    bool
	changed bool
}

func taskPatchFrom(ctx context.Context) *taskPatchAttempt {
	attempt, _ := ctx.Value(taskPatchKey{}).(*taskPatchAttempt)
	return attempt
}

func taskPatchRequiresDetails(contentType string, payload []byte) bool {
	if !strings.HasPrefix(contentType, "application/json-patch+json") {
		return false
	}
	// Include the entire representation when an operation can observe metadata.
	var operations []struct{ Op, Path string }
	if json.Unmarshal(payload, &operations) != nil {
		return true
	}
	for _, operation := range operations {
		if operation.Op == "copy" || operation.Op == "move" {
			return true
		}
		switch operation.Path {
		case "/title", "/description", "/status", "/done", "/done_at", "/percent_done", "/priority", "/due_date", "/repeat_mode", "/repeat_after", "/reminders", "/start_date", "/end_date", "/project_id", "/is_favorite", "/hex_color", "/cover_image_attachment_id", "/bucket_id":
		default:
			return true
		}
	}
	return false
}

func taskPatchCanRetry(header http.Header) bool {
	for _, condition := range []string{"If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since"} {
		if header.Get(condition) != "" {
			return false
		}
	}
	return true
}

// AutoPatch checks JSON Patch tests during its internal GET, then issues a
// full PUT. Retry only when the PUT rolled back before any mutation. Replaying
// the original bytes reruns Huma's tests, validation and format conversion.
func retryChangedTaskPatch(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		request := c.Request()
		if request.Method != http.MethodPatch || c.Path() != GroupPrefix+"/tasks/:task" || db.GetDialect() != builder.SQLITE {
			return next(c)
		}

		payload, err := io.ReadAll(request.Body)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, "Unable to read request body")
		}
		writer := c.Response()
		defer c.SetResponse(writer)
		defer c.SetRequest(request)
		full := taskPatchRequiresDetails(request.Header.Get("Content-Type"), payload)
		retry := taskPatchCanRetry(request.Header)
		const attempts = 4
		for i := range attempts {
			if err := request.Context().Err(); err != nil {
				return err
			}
			attempt := &taskPatchAttempt{full: full}
			req := request.WithContext(context.WithValue(request.Context(), taskPatchKey{}, attempt))
			req.Body = io.NopCloser(bytes.NewReader(payload))
			c.SetRequest(req)
			result := httptest.NewRecorder()
			c.SetResponse(result)
			if err := next(c); err != nil {
				return err
			}
			if retry && attempt.changed && result.Code == http.StatusPreconditionFailed && i+1 < attempts {
				continue
			}
			maps.Copy(writer.Header(), result.Header())
			writer.WriteHeader(result.Code)
			_, err = result.Body.WriteTo(writer)
			return err
		}
		return nil
	}
}

// Ignore volatile, read-only enrichments for ordinary edits. The legacy
// update does write assignees, but by ID, independently of their display order.
func (attempt *taskPatchAttempt) snapshot(body taskReadOneBody) ([]byte, error) {
	if attempt.full || len(attempt.expand) > 0 {
		return json.Marshal(body)
	}
	ids := make([]int64, 0, len(body.Assignees))
	for _, assignee := range body.Assignees {
		if assignee != nil {
			ids = append(ids, assignee.ID)
		}
	}
	slices.Sort(ids)
	body.Assignees, body.Labels, body.Attachments = nil, nil, nil
	body.RelatedTasks, body.CreatedBy, body.Subscription = nil, nil, nil
	body.Updated = time.Time{}
	return json.Marshal(struct {
		Task        taskReadOneBody
		AssigneeIDs []int64
	}{
		Task:        body,
		AssigneeIDs: ids,
	})
}

func updatePatchedTask(ctx context.Context, task *models.Task, a web.Auth) error {
	attempt := taskPatchFrom(ctx)
	if attempt == nil {
		return handler.DoUpdate(ctx, task, a)
	}
	return handler.DoUpdateWithCheck(ctx, task, a, func(s *xorm.Session) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		latest := &models.Task{
			ID:     task.ID,
			Expand: attempt.expand,
		}
		canRead, permission, err := latest.CanRead(s, a)
		if err != nil {
			return err
		}
		if !canRead {
			return handler.ErrReadForbidden()
		}
		if err := latest.ReadOne(s, a); err != nil {
			return err
		}
		current, err := attempt.snapshot(taskReadOneBody{
			Task:          *latest,
			MaxPermission: models.Permission(permission),
		})
		if err != nil {
			return err
		}
		// SQLite task timestamps can be identical for several distinct saves.
		if !bytes.Equal(attempt.base, current) {
			attempt.changed = true
			return huma.Error412PreconditionFailed("The task changed while applying this patch.")
		}
		return ctx.Err()
	})
}

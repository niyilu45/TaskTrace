// SPDX-License-Identifier: AGPL-3.0-or-later
package auth_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"code.vikunja.io/api/pkg/config"
	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/events"
	"code.vikunja.io/api/pkg/files"
	"code.vikunja.io/api/pkg/log"
	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/modules/auth"
	"code.vikunja.io/api/pkg/user"
	"code.vikunja.io/api/pkg/web/handler"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"xorm.io/xorm"
	"xorm.io/xorm/contexts"
)

// Commit between permission/session reads and their first write. A reserved
// writer blocks this background change until commit, without blocking readers.
type saveConcurrentWriter struct {
	engine *xorm.Engine
	armed  atomic.Bool
	table  string
	verb   string
	done   chan error
}

func (h *saveConcurrentWriter) BeforeProcess(c *contexts.ContextHook) (context.Context, error) {
	query := strings.ToLower(strings.TrimSpace(c.SQL))
	if !strings.HasPrefix(query, h.verb) || !strings.Contains(query, h.table) || !h.armed.CompareAndSwap(true, false) {
		return c.Ctx, nil
	}
	committed := make(chan error, 1)
	go func() {
		_, err := h.engine.ID(2).Cols("name").Update(&user.User{Name: fmt.Sprint(time.Now().UnixNano())})
		committed <- err
		h.done <- err
	}()
	select {
	case err := <-committed:
		return c.Ctx, err
	case <-time.After(100 * time.Millisecond):
		return c.Ctx, nil
	}
}
func (*saveConcurrentWriter) AfterProcess(*contexts.ContextHook) error { return nil }

func TestSaveDuringBackgroundWrites(t *testing.T) {
	config.InitDefaultConfig()
	config.DatabaseType.Set("sqlite")
	config.DatabasePath.Set(filepath.Join(t.TempDir(), "saves.db"))
	log.InitLogger()
	engine, err := db.CreateDBEngine()
	require.NoError(t, err)
	engine.SetMaxOpenConns(8)
	t.Cleanup(func() { _ = engine.Close() })
	files.InitTests()
	user.InitTests()
	models.SetupTests()
	require.NoError(t, db.LoadFixtures())
	hook := &saveConcurrentWriter{engine: engine}
	engine.AddHook(hook)
	arm := func(t *testing.T, table, verb string) {
		t.Helper()
		hook.table = table
		hook.verb = verb
		hook.done = make(chan error, 1)
		hook.armed.Store(true)
		t.Cleanup(func() {
			if hook.armed.Swap(false) {
				t.Error("concurrent write hook did not run")
				return
			}
			select {
			case err := <-hook.done:
				require.NoError(t, err)
			case <-time.After(6 * time.Second):
				t.Error("background writer did not resume after save")
			}
		})
	}
	createSession := func(t *testing.T) *models.Session {
		t.Helper()
		s := db.NewSession()
		defer s.Close()
		session, createErr := models.CreateSession(s, 1, "save test", "127.0.0.1", false, nil)
		require.NoError(t, createErr)
		require.NoError(t, s.Commit())
		return session
	}
	t.Run("refresh credentials before save", func(t *testing.T) {
		session := createSession(t)
		arm(t, "sessions", "update")
		result, refreshErr := auth.RefreshSession(session.RefreshToken)
		require.NoError(t, refreshErr, "background writes must not make a valid save session fail")
		assert.NotEmpty(t, result.AccessToken)
		read := db.NewReadSession()
		defer read.Close()
		saved, readErr := models.GetSessionByRefreshToken(read, result.NewRefreshToken)
		require.NoError(t, readErr)
		assert.Equal(t, session.ID, saved.ID)
	})
	t.Run("concurrent refresh cannot consume twice", func(t *testing.T) {
		session := createSession(t)
		var wg sync.WaitGroup
		var winners atomic.Int32
		failures := make(chan error, 8)
		for range 8 {
			wg.Go(func() {
				_, refreshErr := auth.RefreshSession(session.RefreshToken)
				if refreshErr == nil {
					winners.Add(1)
				} else {
					failures <- refreshErr
				}
			})
		}
		wg.Wait()
		close(failures)
		assert.EqualValues(t, 1, winners.Load())
		for refreshErr := range failures {
			var invalid *models.ErrInvalidRefreshToken
			var used *models.ErrRefreshTokenAlreadyUsed
			assert.True(t, errors.As(refreshErr, &invalid) || errors.As(refreshErr, &used), "unexpected refresh error: %v", refreshErr)
		}
	})
	t.Run("upload image after permission read", func(t *testing.T) {
		arm(t, "files", "insert")
		s := db.NewSession()
		defer s.Close()
		defer events.CleanupPending(s)
		content := []byte("image content for save concurrency")
		uploaded, failures, uploadErr := models.UploadTaskAttachments(s, &user.User{ID: 1}, 1, []*models.AttachmentToUpload{
			{
				Reader:   bytes.NewReader(content),
				Filename: "save-image.png",
				Size:     uint64(len(content)),
			},
		})
		if uploadErr != nil || len(failures) != 0 {
			require.NoError(t, s.Rollback())
		} else {
			require.NoError(t, s.Commit())
		}
		require.NoError(t, uploadErr)
		require.Empty(t, failures, "a valid image must not require another Save click")
		require.Len(t, uploaded, 1)
		var saved models.TaskAttachment
		found, readErr := engine.ID(uploaded[0].ID).Get(&saved)
		require.NoError(t, readErr)
		require.True(t, found)
		assert.EqualValues(t, 1, saved.TaskID)
	})
	t.Run("task metadata and reminder save", func(t *testing.T) {
		s := db.NewReadSession()
		task, getErr := models.GetTaskByIDSimple(s, 1)
		require.NoError(t, getErr)
		require.NoError(t, s.Close())
		task.Title = "Saved once with background updates"
		task.Reminders = []*models.TaskReminder{
			{Reminder: time.Now().Add(time.Hour).Truncate(time.Second)},
		}
		arm(t, "tasks", "update")
		require.NoError(t, handler.DoUpdate(context.Background(), &task, &user.User{ID: 1}))
		var saved models.Task
		found, getErr := engine.ID(1).Get(&saved)
		require.NoError(t, getErr)
		require.True(t, found)
		assert.Equal(t, task.Title, saved.Title)
		reminders := []*models.TaskReminder{}
		require.NoError(t, engine.Where("task_id = ?", 1).Find(&reminders))
		require.Len(t, reminders, 1)
		assert.WithinDuration(t, task.Reminders[0].Reminder, reminders[0].Reminder, time.Second)
	})
	t.Run("progress comment saved once", func(t *testing.T) {
		note := &models.TaskComment{
			TaskID:  1,
			Comment: "<h3>Progress concurrency</h3><p>Saved once</p>",
		}
		arm(t, "task_comments", "insert")
		require.NoError(t, handler.DoCreate(context.Background(), note, &user.User{ID: 1}))
		count, countErr := engine.Where("id = ? AND comment = ?", note.ID, note.Comment).Count(&models.TaskComment{})
		require.NoError(t, countErr)
		assert.EqualValues(t, 1, count)
	})
	t.Run("upload permission denial remains enforced", func(t *testing.T) {
		s := db.NewSession()
		defer s.Close()
		uploaded, failures, uploadErr := models.UploadTaskAttachments(s, &user.User{ID: 1}, 34, nil)
		var forbidden models.ErrGenericForbidden
		assert.ErrorAs(t, uploadErr, &forbidden)
		assert.Empty(t, uploaded)
		assert.Empty(t, failures)
	})
	t.Run("shared member saves content on first attempt", func(t *testing.T) {
		dataRoot, repository := t.TempDir(), t.TempDir()
		t.Setenv("TASKTRACE_DATA_ROOT", dataRoot)
		t.Setenv("TASKTRACE_TEAM_ROOT", repository)
		manifest := &models.TaskTraceTeamManifest{
			Schema:   1,
			ShareID:  "save-concurrency",
			RootNode: "root",
			Owner:    "user2",
			Members:  []string{"user1", "user2"},
			Permissions: map[string][]models.TaskTraceTeamMemberPermission{
				"root": {
					{Username: "user1", Read: true, Write: true},
					{Username: "user2", Read: true, Write: true, Owner: true},
				},
			},
		}
		writeJSON := func(path string, value any) {
			t.Helper()
			raw, encodeErr := json.Marshal(value)
			require.NoError(t, encodeErr)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, os.WriteFile(path, raw, 0o600))
		}
		manifestPath := filepath.Join(repository, "tasks", manifest.ShareID, "manifest.json")
		writeJSON(manifestPath, manifest)
		writeJSON(filepath.Join(dataRoot, "team-sync.json"), map[string]any{
			"schema":    1,
			"device_id": "save-test",
			"bindings": []models.TaskTraceTeamBinding{
				{
					ShareID:    manifest.ShareID,
					Repository: repository,
					Owner:      manifest.Owner,
					RootTaskID: 1,
					ProjectID:  1,
					NodeTasks:  map[string]int64{"root": 1},
				},
			},
		})
		actor := &user.User{ID: 1, Username: "user1"}
		t.Run("image and attachment", func(t *testing.T) {
			arm(t, "files", "insert")
			s := db.NewSession()
			defer s.Close()
			defer events.CleanupPending(s)
			uploaded, failures, uploadErr := models.UploadTaskAttachments(s, actor, 1, []*models.AttachmentToUpload{
				{
					Reader:   bytes.NewReader([]byte("shared image")),
					Filename: "shared.png",
					Size:     12,
				},
			})
			if uploadErr != nil || len(failures) != 0 {
				require.NoError(t, s.Rollback())
			} else {
				require.NoError(t, s.Commit())
			}
			require.NoError(t, uploadErr)
			require.Empty(t, failures)
			require.Len(t, uploaded, 1)
		})
		t.Run("outstanding and note create update", func(t *testing.T) {
			note := &models.TaskComment{
				TaskID:  1,
				Comment: `<h3 data-tasktrace-comment-type="outstanding">Shared list</h3><ul><li data-id="new-item" data-priority="7">New member item<aside data-tasktrace-outstanding-note="true" hidden><p>Member note</p></aside></li></ul>`,
			}
			t.Run("create", func(t *testing.T) {
				arm(t, "task_comments", "insert")
				require.NoError(t, handler.DoCreate(context.Background(), note, actor))
			})
			t.Run("update", func(t *testing.T) {
				arm(t, "task_comments", "update")
				note.Comment = strings.ReplaceAll(note.Comment, "Member note", "Updated member note")
				require.NoError(t, handler.DoUpdate(context.Background(), note, actor))
			})
			var stored models.TaskComment
			found, readErr := engine.ID(note.ID).Get(&stored)
			require.NoError(t, readErr)
			require.True(t, found)
			assert.Contains(t, stored.Comment, "Updated member note")
			count, countErr := engine.Where("task_id = ? AND comment LIKE ?", 1, `%data-tasktrace-comment-type="outstanding"%`).Count(&models.TaskComment{})
			require.NoError(t, countErr)
			assert.EqualValues(t, 1, count, "activity and sync must not duplicate the mutable list")
		})
		t.Run("read only denial does not change content", func(t *testing.T) {
			manifest.Permissions["root"][0].Write = false
			writeJSON(manifestPath, manifest)
			comment := &models.TaskComment{TaskID: 1, Comment: "Denied member content"}
			saveErr := handler.DoCreate(context.Background(), comment, actor)
			assert.Error(t, saveErr)
			assert.Zero(t, comment.ID)
			count, countErr := engine.Where("comment = ?", comment.Comment).Count(&models.TaskComment{})
			require.NoError(t, countErr)
			assert.Zero(t, count)
		})
	})

}

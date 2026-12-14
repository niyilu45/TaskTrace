// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/user"
	"github.com/stretchr/testify/require"
)

func TestTaskTraceSharedOutstandingCurrentListPermission(t *testing.T) {
	actor, _, manifest, path := taskTraceSharedParentForSubtask(t, true)
	s := db.NewSession()
	defer s.Close()
	originalAuthor := &user.User{ID: 2, Username: "user2"}
	body := taskTraceTeamOutstandingHTML(map[string]string{"old": "Original item"}, []string{"old"})
	older := &TaskComment{TaskID: 1, Comment: body}
	require.NoError(t, older.Create(s, originalAuthor))
	current := &TaskComment{TaskID: 1, Comment: taskTraceTeamOutstandingHTML(map[string]string{"old": "Current item"}, []string{"old"})}
	require.NoError(t, current.Create(s, originalAuthor))
	ordinary := &TaskComment{TaskID: 1, Comment: "A personal comment"}
	require.NoError(t, ordinary.Create(s, originalAuthor))
	require.NoError(t, s.Commit())
	updatedBody := taskTraceTeamOutstandingHTML(map[string]string{"old": "Current item", "new": "Added by receiving member"}, []string{"old", "new"})
	for _, candidate := range []*TaskComment{
		{ID: older.ID, TaskID: 1, Comment: updatedBody},
		{ID: ordinary.ID, TaskID: 1, Comment: updatedBody},
		{ID: current.ID, TaskID: 1, Comment: "Replace shared list with a personal comment"},
	} {
		allowed, err := candidate.CanUpdate(s, actor)
		require.NoError(t, err)
		require.False(t, allowed, "only the current canonical list may be edited by another writer")
	}
	update := &TaskComment{ID: current.ID, TaskID: 1, Comment: updatedBody}
	allowed, err := update.CanDelete(s, actor)
	require.NoError(t, err)
	require.False(t, allowed, "shared list editing does not grant comment deletion")
	allowed, err = update.CanUpdate(s, actor)
	require.NoError(t, err)
	require.True(t, allowed)
	require.NoError(t, update.Update(s, actor))
	require.NoError(t, s.Commit())
	list, err := taskTraceReadOutstanding(s, 1)
	require.NoError(t, err)
	require.Len(t, list.items, 2)
	require.Contains(t, list.original, "Added by receiving member")
	manifest.Permissions["root"][1].Write = false
	require.NoError(t, taskTraceTeamWriteJSON(path, &manifest))
	allowed, err = update.CanUpdate(s, actor)
	require.NoError(t, err)
	require.False(t, allowed, "read-only task recipients cannot mutate the list")
}

func TestTaskTraceTeamDisconnectedPermissionRecovery(t *testing.T) {
	actor, _, manifest, path := taskTraceSharedParentForSubtask(t, true)
	s := db.NewSession()
	defer s.Close()
	comment := &TaskComment{TaskID: 1, Comment: "draft"}
	check := func(want bool) {
		t.Helper()
		allowed, err := comment.CanCreate(s, actor)
		require.NoError(t, err)
		require.Equal(t, want, allowed)
	}
	check(true)
	require.NoError(t, os.Rename(path, path+".offline"))
	allowed, err := comment.CanCreate(s, actor)
	var offline ErrTaskTraceTeamUnavailable
	require.ErrorAs(t, err, &offline)
	require.False(t, allowed)
	require.Equal(t, http.StatusServiceUnavailable, offline.HTTPError().HTTPCode)
	require.Equal(t, 5033, offline.HTTPError().Code)
	owner := &user.User{ID: 2, Username: "user2"}
	allowed, err = taskTraceTeamCanWriteLocalTask(owner, 1, s)
	require.NoError(t, err)
	require.True(t, allowed)
	require.NoError(t, os.Rename(path+".offline", path))
	check(true)
	require.NoError(t, os.WriteFile(taskTraceCompletionStatePath(path), []byte("unreadable completion"), 0o600))
	check(true)
	manifest.Members = []string{"user2"}
	require.NoError(t, taskTraceTeamWriteJSON(path, manifest))
	check(false) // An old per-item grant cannot restore membership.
	manifest.Members = append(manifest.Members, actor.Username)
	manifest.Permissions["root"][1].Write = false
	require.NoError(t, taskTraceTeamWriteJSON(path, manifest))
	check(false)
	manifest.Permissions["root"][1].Write = true
	require.NoError(t, taskTraceTeamWriteJSON(path, manifest))
	check(true)
}

func TestTaskTraceSharedOutstandingItemLocks(t *testing.T) {
	actor, _, manifest, path := taskTraceSharedParentForSubtask(t, true)
	s := db.NewSession()
	defer s.Close()
	body := taskTraceTeamOutstandingHTML(map[string]string{"x": "Protected", "y": "Editable"}, []string{"x", "y"})
	list := &TaskComment{TaskID: 1, Comment: body}
	require.NoError(t, list.Create(s, actor))
	require.NoError(t, s.Commit())
	key := taskTraceTeamPermissionKey("root", "x")
	manifest.Permissions[key] = []TaskTraceTeamMemberPermission{{Username: actor.Username, Read: true}}
	require.NoError(t, taskTraceTeamWriteJSON(path, manifest))

	check := func(next string, want bool) {
		t.Helper()
		edit := &TaskComment{TaskID: 1, ID: list.ID, Comment: next}
		allowed, err := edit.CanUpdate(s, actor)
		if want {
			require.NoError(t, err)
		} else {
			var denied errTaskTraceOutstandingReadOnly
			require.ErrorAs(t, err, &denied)
			require.Equal(t, http.StatusForbidden, denied.HTTPError().HTTPCode)
			require.Equal(t, 4036, denied.HTTPError().Code)
		}
		require.Equal(t, want, allowed)
	}
	check(strings.ReplaceAll(body, "Protected", "Changed"), false)
	check(strings.ReplaceAll(body, "Protected", "Protected<aside>Note</aside>"), false)
	check(strings.ReplaceAll(body, "data-id=\"x\"", "data-id=\"x\" data-done=\"true\""), false)
	check(taskTraceTeamOutstandingHTML(map[string]string{"y": "Editable"}, nil), false)
	check(strings.ReplaceAll(body, "Editable", "Changed"), true)
	check(strings.ReplaceAll(body, "data-id=\"x\"", "data-id=\"x\" data-priority=\"1\" data-progress=\"0\""), true)
	deleting := &TaskComment{TaskID: 1, ID: list.ID}
	allowed, err := deleting.CanDelete(s, actor)
	require.False(t, allowed)
	require.ErrorAs(t, err, &errTaskTraceOutstandingReadOnly{})
	move := &TaskTraceOutstandingMove{TaskID: 1, TargetTaskID: 1, ItemID: "x"}
	allowed, err = move.CanCreate(s, actor)
	require.False(t, allowed)
	require.ErrorAs(t, err, &errTaskTraceOutstandingReadOnly{})
	manifest.Permissions[key][0].Write = true
	require.NoError(t, taskTraceTeamWriteJSON(path, manifest))
	check(strings.ReplaceAll(body, "Protected", "Changed"), true)
}

func TestTaskTraceSharedOutstandingExplicitItemGrant(t *testing.T) {
	actor, _, manifest, path := taskTraceSharedParentForSubtask(t, false)
	s := db.NewSession()
	defer s.Close()
	key := taskTraceTeamPermissionKey("root", "x")
	manifest.Permissions[key] = []TaskTraceTeamMemberPermission{{Username: actor.Username, Read: true, Write: true}}
	require.NoError(t, taskTraceTeamWriteJSON(path, manifest))
	body := taskTraceTeamOutstandingHTML(map[string]string{"x": "Editable", "y": "Protected"}, []string{"x", "y"})
	list := &TaskComment{TaskID: 1, Comment: body}
	require.NoError(t, list.Create(s, &user.User{ID: 2, Username: "user2"}))
	require.NoError(t, s.Commit())
	edited := strings.ReplaceAll(body, "Editable", "Updated")
	change := &TaskComment{TaskID: 1, ID: list.ID, Comment: edited}
	can, err := change.CanUpdate(s, actor)
	require.NoError(t, err)
	require.True(t, can)
	can, err = change.CanDelete(s, actor)
	require.NoError(t, err)
	require.False(t, can)
	can, err = change.CanCreate(s, actor)
	require.NoError(t, err)
	require.False(t, can)
	for _, forbidden := range []string{
		edited + "<p>Extra prose</p>",
		strings.ReplaceAll(edited, "Protected", "Replaced"),
		strings.ReplaceAll(edited, "</ul>", "<li data-id=\"z\">Additional</li></ul>"),
		taskTraceTeamOutstandingHTML(map[string]string{"x": "Only"}, nil),
	} {
		change.Comment = forbidden
		can, _ = change.CanUpdate(s, actor)
		require.False(t, can)
	}
	manifest.Permissions["root"][1].Read = false
	require.NoError(t, taskTraceTeamWriteJSON(path, manifest))
	change.Comment = edited
	can, err = change.CanUpdate(s, actor)
	require.NoError(t, err)
	require.False(t, can)
}

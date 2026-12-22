// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/files"
	"code.vikunja.io/api/pkg/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTaskTraceTeamAttachmentImportIntegrity(t *testing.T) {
	db.LoadAndAssertFixtures(t)
	s := db.NewSession()
	defer s.Close()
	actor := &user.User{ID: 1, Username: "user1"}
	task := &Task{Title: "attachment import test", ProjectID: 1}
	require.NoError(t, task.Create(s, actor))
	binding := &TaskTraceTeamBinding{Repository: t.TempDir(), ShareID: "share"}
	content := []byte("verified shared attachment")
	sum := sha256.Sum256(content)
	shared := TaskTraceTeamAttachment{ID: hex.EncodeToString(sum[:]), Name: "attachment.txt"}
	path := taskTraceTeamAttachmentBlobPath(binding, shared.ID)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte("X"), len(content)), 0o600))

	_, err := taskTraceTeamImportAttachment(s, actor, binding, task.ID, shared)
	require.ErrorContains(t, err, "failed integrity check")
	count, err := s.Where("task_id = ?", task.ID).Count(&TaskAttachment{})
	require.NoError(t, err)
	require.Zero(t, count)

	require.NoError(t, os.WriteFile(path, content, 0o600))
	id, err := taskTraceTeamImportAttachment(s, actor, binding, task.ID, shared)
	require.NoError(t, err)
	attachments, err := getTaskAttachmentsByTaskIDs(s, []int64{task.ID})
	require.NoError(t, err)
	require.Len(t, attachments, 1)
	require.Equal(t, id, attachments[0].ID)
	require.Equal(t, uint64(len(content)), attachments[0].File.Size)
}

func TestTaskTraceTeamPublishVerifiedAttachment(t *testing.T) {
	db.LoadAndAssertFixtures(t)
	s := db.NewSession()
	defer s.Close()
	content := []byte("correct")
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	size := uint64(len(content))
	path := filepath.Join(t.TempDir(), digest)
	upload := func(data []byte) *files.File {
		file := &TaskAttachment{TaskID: 2}
		require.NoError(t, file.NewAttachment(s, bytes.NewReader(data), "file.txt", uint64(len(data)), &user.User{ID: 1}))
		return file.File
	}
	good, wrong := upload(content), upload([]byte("invalid"))
	read := func() []byte {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		return data
	}
	publish := func(source *files.File) error {
		return taskTraceTeamPublishAttachment(path, source, digest, size, &taskTraceBlobAudit{})
	}
	require.NoError(t, publish(good))
	require.Equal(t, content, read())
	for i, damage := range [][]byte{[]byte("invalid"), content[:1]} {
		require.NoError(t, os.WriteFile(path, damage, 0o600))
		stamp := time.Unix(1700000000+int64(i), 0)
		require.NoError(t, os.Chtimes(path, stamp, stamp))
		require.ErrorContains(t, publish(wrong), "changed during synchronization")
		require.Equal(t, damage, read(), "a damaged source must not replace an existing file")
		require.NoError(t, publish(good))
		require.Equal(t, content, read())
	}
	matches, err := filepath.Glob(path + ".tmp-*")
	require.NoError(t, err)
	require.Empty(t, matches)
	require.Error(t, taskTraceTeamPublishAttachment(filepath.Dir(path), good, digest, size, nil))
}

func TestTaskTraceTeamAttachmentAuditBudget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared")
	require.NoError(t, os.WriteFile(path, []byte("image"), 0o600))
	info, err := os.Lstat(path)
	require.NoError(t, err)
	var audit taskTraceBlobAudit
	for range 8 {
		require.True(t, audit.inspect(path, "digest", info))
	}
	require.False(t, audit.inspect(path, "digest", info))
	fresh := &taskTraceBlobAudit{}
	require.True(t, fresh.inspect(path, "digest", info), "retry a deferred file on the next pass")
	taskTraceRememberBlob(path, "digest", info)
	require.False(t, fresh.inspect(path, "digest", info), "avoid reading unchanged images")
	taskTraceSharedBlobs.Lock()
	entry := taskTraceSharedBlobs.files[path]
	entry.checked = time.Now().Add(-time.Hour)
	taskTraceSharedBlobs.files[path] = entry
	taskTraceSharedBlobs.Unlock()
	require.True(t, fresh.inspect(path, "digest", info), "cached checks must expire")
	stamp := info.ModTime().Add(-time.Hour)
	require.NoError(t, os.Chtimes(path, stamp, stamp))
	changed, err := os.Lstat(path)
	require.NoError(t, err)
	require.True(t, audit.inspect(path, "digest", changed), "changed files must not be deferred")
	require.False(t, taskTraceSameBlob(path, info))
}

func TestTaskTraceTeamAttachmentExportAllocation(t *testing.T) {
	db.LoadAndAssertFixtures(t)
	s := db.NewSession()
	defer s.Close()
	actor := &user.User{ID: 1, Username: "user1"}
	task := &Task{Title: "streamed attachment export", ProjectID: 1}
	require.NoError(t, task.Create(s, actor))
	const size = 16 << 20
	content := bytes.Repeat([]byte("a"), size)
	attachment := &TaskAttachment{TaskID: task.ID}
	require.NoError(t, attachment.NewAttachment(s, bytes.NewReader(content), "large.txt", size, actor))
	binding := &TaskTraceTeamBinding{Repository: t.TempDir(), ShareID: "share"}

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rows, err := taskTraceTeamExportAttachments(s, binding, task.ID, "node")
	runtime.ReadMemStats(&after)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, uint64(size), rows[0].Size)
	sum := sha256.Sum256(content)
	require.Equal(t, hex.EncodeToString(sum[:]), rows[0].ID)
	allocated := after.TotalAlloc - before.TotalAlloc
	t.Logf("allocated %.3f MiB exporting a 16 MiB attachment", float64(allocated)/(1<<20))
	require.Less(t, allocated, uint64(size/2), "export must not allocate a whole-file buffer")
}

func TestTaskTraceTeamAttachmentExactSourceMapping(t *testing.T) {
	attachments := []TaskTraceTeamAttachment{
		{ID: "photo", SourceTaskID: 42, SourceAttachmentID: 1},
		{ID: "photo-two", SourceTaskID: 42, SourceAttachmentID: 2},
		{ID: "photo-eleven", SourceTaskID: 42, SourceAttachmentID: 11},
	}
	binding := &TaskTraceTeamBinding{
		NodeTasks:        map[string]int64{"node": 42},
		LocalAttachments: map[string]int64{"node:photo": 2, "node:photo-two": 1, "node:photo-eleven": 33},
	}
	body := `<p><img src="/api/v1/tasks/42/attachments/1"><img src="/api/v2/tasks/42/attachments/2"><a href="/api/v1/tasks/42/attachments/11">file</a><img src="/api/v1/tasks/42/attachments/111"></p>`
	want := `<p><img src="/api/v1/tasks/42/attachments/2"><img src="/api/v2/tasks/42/attachments/1"><a href="/api/v1/tasks/42/attachments/33">file</a><img src="/api/v1/tasks/42/attachments/111"></p>`
	canonical := `<p><img src="tasktrace-team-attachment:photo"/><img src="tasktrace-team-attachment:photo-two"/><a href="tasktrace-team-attachment:photo-eleven">file</a><img src="/api/v1/tasks/42/attachments/111"/></p>`
	for _, rows := range [][]TaskTraceTeamAttachment{attachments, {attachments[2], attachments[1], attachments[0]}} {
		assert.Equal(t, want, taskTraceTeamRewriteAttachments(body, 42, rows, binding))
		assert.Equal(t, canonical, taskTraceTeamCanonicalHTML(body, rows))
		assert.Equal(t, `<img src="/api/v1/tasks/42/attachments/33">`, taskTraceTeamRewriteAttachments(`<img src="tasktrace-team-attachment:photo-eleven">`, 42, rows, binding))
	}
}

func TestTaskTraceTeamAttachmentSameURLAcrossDevices(t *testing.T) {
	const image = `<img src="/api/v2/tasks/42/attachments/1">`
	a := TaskTraceTeamAttachment{ID: "local-photo", SourceTaskID: 42, SourceAttachmentID: 1}
	b := TaskTraceTeamAttachment{ID: "remote-photo", SourceTaskID: 42, SourceAttachmentID: 1}
	peer := TaskTraceTeamTask{NodeID: "node", Description: image, Outstanding: taskTraceTeamOutstandingHTML(map[string]string{"one": image}, nil), Attachments: []TaskTraceTeamAttachment{b}}
	local := TaskTraceTeamTask{NodeID: "node", Attachments: []TaskTraceTeamAttachment{a}}
	binding := &TaskTraceTeamBinding{NodeTasks: map[string]int64{"node": 42}, LocalAttachments: map[string]int64{"node:local-photo": 1, "node:remote-photo": 7}}
	for _, field := range []string{"description", "outstanding:one"} {
		value, _, conflict := taskTraceTeamFindField([]TaskTraceTeamSnapshot{{Actor: "peer", Tasks: []TaskTraceTeamTask{peer}}}, "node", field, "", "", local)
		require.False(t, conflict)
		merged := taskTraceTeamCanonicalHTML(value, []TaskTraceTeamAttachment{a, b})
		require.Contains(t, merged, "tasktrace-team-attachment:remote-photo")
		require.Contains(t, taskTraceTeamRewriteAttachments(merged, 42, []TaskTraceTeamAttachment{a, b}, binding), "/tasks/42/attachments/7")
	}
}

func TestTaskTraceTeamAttachmentReupload(t *testing.T) {
	binding := &TaskTraceTeamBinding{LocalAttachments: map[string]int64{"node:picture": 9, "node:hidden": 12, "other:picture": 1}}
	fresh := func(id int64) TaskTraceTeamAttachment {
		return TaskTraceTeamAttachment{ID: "picture", SourceTaskID: 42, SourceAttachmentID: id, localSource: &files.File{}}
	}
	rows := taskTraceTeamRefreshAttachmentBindings(binding, "node", []TaskTraceTeamAttachment{fresh(11), fresh(10)})
	require.Equal(t, map[string]int64{"node:picture": 10, "node:hidden": 12, "other:picture": 1}, binding.LocalAttachments)
	require.Len(t, rows, 3)
	require.Nil(t, rows[2].localSource, "the previous URL must not re-upload the file")
	replacements := taskTraceTeamLocalReplacements(42, rows)
	require.Equal(t, "/api/v1/tasks/42/attachments/10", replacements["/api/v1/tasks/42/attachments/9"])
	require.Equal(t, "/api/v2/tasks/42/attachments/10", replacements["/api/v2/tasks/42/attachments/9"])
	require.Empty(t, taskTraceTeamLocalReplacements(4, rows))
	rows = taskTraceTeamRefreshAttachmentBindings(binding, "node", []TaskTraceTeamAttachment{fresh(8), fresh(10)})
	require.EqualValues(t, 10, binding.LocalAttachments["node:picture"], "prefer a still-valid local ID")
	require.Len(t, rows, 2)
	require.Empty(t, taskTraceTeamLocalReplacements(42, rows))
}

func TestTaskTraceTeamAttachmentRepairMergedReferencesOnly(t *testing.T) {
	db.LoadAndAssertFixtures(t)
	s := db.NewSession()
	t.Cleanup(func() { _ = s.Close() })
	actor := &user.User{ID: 1, Username: "user1"}
	task := &Task{Title: "Repair local references", ProjectID: 1}
	require.NoError(t, task.Create(s, actor))
	content := []byte("reused content")
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	key := taskTraceTeamLocalAttachmentKey("root", digest)
	binding := &TaskTraceTeamBinding{Repository: t.TempDir(), ShareID: "share", NodeTasks: map[string]int64{"root": task.ID}, LocalAttachments: map[string]int64{key: 999999}}
	path := taskTraceTeamAttachmentBlobPath(binding, digest)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, content, 0o600))
	missing, err := taskTraceTeamMissingAttachments(s, binding, nil)
	require.NoError(t, err)
	require.EqualValues(t, 999999, missing["root"][digest])
	file := TaskTraceTeamAttachment{ID: digest, Name: "shared.txt", SourceTaskID: 22, SourceAttachmentID: 123}
	previous := fmt.Sprintf("/api/v2/tasks/%d/attachments/999999", task.ID)
	edited := TaskTraceTeamTask{NodeID: "root", Attachments: []TaskTraceTeamAttachment{file, file}, Comments: []TaskTraceTeamComment{
		{Deleted: true, Body: previous},
		{Body: `<p data-tasktrace-comment-type="item-activity" data-item-id="x">` + previous + "</p>"},
	}}
	replacements := map[string]string{}
	require.NoError(t, taskTraceTeamRepairAttachments(s, actor, binding, edited, missing["root"], replacements))
	require.Empty(t, replacements)
	count, err := s.Where("task_id = ?", task.ID).Count(&TaskAttachment{})
	require.NoError(t, err)
	require.Zero(t, count, "stale metadata or an activity must not restore a removed file")
	edited.Comments = append(edited.Comments, TaskTraceTeamComment{Body: `<a href="` + previous + `">shared</a>`})
	require.NoError(t, taskTraceTeamRepairAttachments(s, actor, binding, edited, missing["root"], replacements))
	require.NotEqualValues(t, 999999, binding.LocalAttachments[key])
	require.Contains(t, edited.Comments[2].Body, fmt.Sprintf("/api/v2/tasks/%d/attachments/%d", task.ID, binding.LocalAttachments[key]))
	count, err = s.Where("task_id = ?", task.ID).Count(&TaskAttachment{})
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	missing, err = taskTraceTeamMissingAttachments(s, binding, nil)
	require.NoError(t, err)
	require.Empty(t, missing)
	binding.NodeTasks["root"] = task.ID + 1
	missing, err = taskTraceTeamMissingAttachments(s, binding, nil)
	require.NoError(t, err)
	require.Equal(t, binding.LocalAttachments[key], missing["root"][digest], "a file ID on another task cannot satisfy the mapping")
}

func TestTaskTraceTeamAttachmentRenameCommentTie(t *testing.T) {
	db.LoadAndAssertFixtures(t)
	s := db.NewSession()
	t.Cleanup(func() { _ = s.Close() })
	actor := &user.User{ID: 1, Username: "user1"}
	task := &Task{Title: "Progress before photo replacement", ProjectID: 1}
	require.NoError(t, task.Create(s, actor))
	body := func(id int64) string {
		return taskTraceTeamAddMarker(fmt.Sprintf(`<p><img src="/api/v1/tasks/%d/attachments/%d"></p>`, task.ID, id), "daily", "user2")
	}
	stamp := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	original := &TaskComment{TaskID: task.ID, Comment: body(9), Created: stamp, Updated: stamp}
	require.NoError(t, original.CreateWithTimestamps(s, actor))
	event := TaskTraceTeamComment{ID: "daily", Author: "user2", Body: body(10), Created: stamp, Updated: stamp}
	projection := taskTraceTeamCommentProjection{manifest: &TaskTraceTeamManifest{}, replacements: map[string]string{}}
	taskTraceTeamRegisterReplacement(projection.replacements, task.ID, 9, 10)
	require.NoError(t, taskTraceTeamMergeComments(s, actor, &TaskTraceTeamBinding{}, "root", "user1", task.ID, []TaskTraceTeamComment{event}, projection))
	var stored TaskComment
	found, err := s.ID(original.ID).Get(&stored)
	require.NoError(t, err)
	require.True(t, found)
	require.Contains(t, stored.Comment, "/attachments/10")
	require.True(t, stored.Updated.Equal(stamp))
}

func TestTaskTraceTeamAttachmentLastSource(t *testing.T) {
	binding := &TaskTraceTeamBinding{
		NodeTasks:        map[string]int64{"node": 4},
		LocalAttachments: map[string]int64{"node:live": 1, "node:unused": 2, "node:moved": 4, "node:other": 5},
	}
	old := &TaskTraceTeamSnapshot{Tasks: []TaskTraceTeamTask{{NodeID: "node", Attachments: []TaskTraceTeamAttachment{
		{ID: "live", SourceTaskID: 4, SourceAttachmentID: 1, localSource: &files.File{}},
		{ID: "unused", SourceTaskID: 4, SourceAttachmentID: 2},
		{ID: "moved", SourceTaskID: 4, SourceAttachmentID: 3},
		{ID: "other", SourceTaskID: 8, SourceAttachmentID: 5},
	}}}}
	current := &TaskTraceTeamSnapshot{Tasks: []TaskTraceTeamTask{{
		NodeID:      "node",
		Description: "<img src=\"/api/v2/tasks/4/attachments/1\"><img src=\"/api/v1/tasks/4/attachments/3\">",
		Outstanding: "<img src=\"tasktrace-team-attachment:other\">",
	}}}
	taskTraceTeamRetainReferencedAttachments(binding, current, old)
	taskTraceTeamRetainReferencedAttachments(binding, current, old)
	require.Len(t, current.Tasks[0].Attachments, 1)
	require.Equal(t, "live", current.Tasks[0].Attachments[0].ID)
	require.Nil(t, current.Tasks[0].Attachments[0].localSource)
	require.NotNil(t, old.Tasks[0].Attachments[0].localSource)
}

func TestTaskTraceTeamAttachmentDailyHistory(t *testing.T) {
	const photo = "/api/v1/tasks/4/attachments/1"
	daily := func(id, parent, body string) TaskTraceTeamComment {
		html := fmt.Sprintf("<h3 data-tasktrace-team-merged=\"%s\">每日进展 · 2026-12-16</h3><p>%s</p>", parent, body) //nolint:gosmopolitan // Persisted daily progress format.
		return TaskTraceTeamComment{ID: id, Body: taskTraceTeamAddMarker(html, id, "bob")}
	}
	first := daily("a", "", "<img src=\""+photo+"\">")
	next := daily("b", "a", "No picture")
	task := TaskTraceTeamTask{Comments: []TaskTraceTeamComment{next, first}}
	require.NotContains(t, taskTraceTeamLiveAttachmentRefs(task), photo)
	task.Comments = []TaskTraceTeamComment{first}
	require.Contains(t, taskTraceTeamLiveAttachmentRefs(task), photo)
	task.ProgressArchive = taskTraceProgressArchive{
		taskTraceArchiveCause("b"): {taskTraceArchiveParent("2026-12-16", "bob", "a")},
	}
	require.NotContains(t, taskTraceTeamLiveAttachmentRefs(task), photo)
	task.Comments = append(task.Comments, TaskTraceTeamComment{Body: "<p>" + photo + "</p>"})
	require.Contains(t, taskTraceTeamLiveAttachmentRefs(task), photo, "an active discussion still uses the picture")
}

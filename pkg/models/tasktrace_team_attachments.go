// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"code.vikunja.io/api/pkg/files"
	"code.vikunja.io/api/pkg/web"
	"xorm.io/xorm"
)

func taskTraceTeamCopyAttachment(destination io.Writer, source io.Reader) (digest string, size uint64, err error) {
	hash := sha256.New()
	count, err := io.Copy(io.MultiWriter(destination, hash), source)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hash.Sum(nil)), uint64(count), nil
}

// Avoid downloading every unchanged image twice per sync across a LAN.
// Only successful checks are cached. Import and recovery always hash their
// own bytes. Even a file replaced with its old timestamp is rechecked later.
type taskTraceVerifiedBlob struct {
	digest            string
	modified, checked time.Time
}

var taskTraceSharedBlobs = struct {
	sync.Mutex
	files map[string]taskTraceVerifiedBlob
}{files: make(map[string]taskTraceVerifiedBlob)}

func taskTraceRememberBlob(path, digest string, info os.FileInfo) {
	taskTraceSharedBlobs.Lock()
	defer taskTraceSharedBlobs.Unlock()
	if len(taskTraceSharedBlobs.files) >= 4096 {
		for key := range taskTraceSharedBlobs.files {
			delete(taskTraceSharedBlobs.files, key)
			break
		}
	}
	taskTraceSharedBlobs.files[path] = taskTraceVerifiedBlob{digest: digest, modified: info.ModTime(), checked: time.Now()}
}

// Limit routine readback under the shared write lock, particularly on a
// cold start. Missing, resized and known changed files take precedence.
// Allow one large file to make progress even when it exceeds the budget.
type taskTraceBlobAudit struct {
	count int
	bytes uint64
}

func (audit *taskTraceBlobAudit) inspect(path, expected string, info os.FileInfo) bool {
	if audit == nil {
		return true // A failed replace must be checked without using the cache.
	}
	taskTraceSharedBlobs.Lock()
	known, ok := taskTraceSharedBlobs.files[path]
	taskTraceSharedBlobs.Unlock()
	if ok {
		if known.digest != expected || !known.modified.Equal(info.ModTime()) {
			return true
		}
		if time.Since(known.checked) < 10*time.Minute {
			return false
		}
	}
	size := uint64(info.Size())
	if audit.count >= 8 || (audit.count > 0 && audit.bytes+size > 4<<20) {
		return false
	}
	audit.count++
	audit.bytes += size
	return true
}

func taskTraceSameBlob(path string, opened os.FileInfo) bool {
	now, err := os.Lstat(path)
	return err == nil && now.Mode().IsRegular() && now.Size() == opened.Size() &&
		now.ModTime().Equal(opened.ModTime()) && os.SameFile(opened, now)
}

func taskTraceSharedBlobMatches(path, expected string, size uint64, audit *taskTraceBlobAudit) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() < 0 {
		return false, errors.New("invalid shared attachment file")
	}
	if uint64(info.Size()) != size {
		return false, nil
	}
	if !audit.inspect(path, expected, info) {
		return true, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return false, err
	}
	if !opened.Mode().IsRegular() || opened.Size() != info.Size() || !os.SameFile(info, opened) {
		return false, errors.New("shared attachment changed before verification")
	}
	digest, count, err := taskTraceTeamCopyAttachment(io.Discard, io.LimitReader(file, opened.Size()+1))
	if err != nil {
		return false, err
	}
	if !taskTraceSameBlob(path, opened) {
		return false, errors.New("shared attachment changed during verification")
	}
	if digest != expected || count != size {
		return false, nil
	}
	taskTraceRememberBlob(path, expected, opened)
	return true, nil
}

func taskTraceTeamPublishAttachment(path string, source *files.File, expected string, size uint64, audit *taskTraceBlobAudit) error {
	if ok, err := taskTraceSharedBlobMatches(path, expected, size, audit); err != nil || ok {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := source.LoadFileByID(); err != nil {
		return err
	}
	defer source.File.Close()
	temp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	digest, count, copyErr := taskTraceTeamCopyAttachment(temp, source.File)
	staged, statErr := temp.Stat()
	if err := errors.Join(copyErr, statErr, temp.Close()); err != nil {
		return err
	}
	if digest != expected || count != size {
		return fmt.Errorf("local attachment %q changed during synchronization", source.Name)
	}
	if err := taskTraceTeamReplaceFile(temp.Name(), path); err != nil {
		// Another writer may already have repaired the blob. Mere existence
		// is not enough to treat a failed replacement as a successful sync.
		if ok, checkErr := taskTraceSharedBlobMatches(path, expected, size, nil); !ok {
			return errors.Join(err, checkErr)
		}
	} else if taskTraceSameBlob(path, staged) {
		taskTraceRememberBlob(path, expected, staged)
	}
	return nil
}

func taskTraceTeamImportAttachment(s *xorm.Session, a web.Auth, binding *TaskTraceTeamBinding, taskID int64, shared TaskTraceTeamAttachment) (int64, error) {
	integrityError := func() error { return fmt.Errorf("shared attachment %s failed integrity check", shared.Name) }
	if _, err := hex.DecodeString(shared.ID); len(shared.ID) != sha256.Size*2 || err != nil {
		return 0, integrityError()
	}
	path := taskTraceTeamAttachmentBlobPath(binding, shared.ID)
	source, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("read shared attachment %s: %w", shared.Name, err)
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, integrityError()
	}
	if err := files.CheckSizeLimit(uint64(info.Size())); err != nil {
		return 0, ErrTaskAttachmentIsTooLarge{Size: uint64(info.Size())}
	}
	// Stage the same bytes that were hashed. Reading the shared file again
	// after validation would let a concurrent writer change the imported data.
	temp, err := os.CreateTemp("", "tasktrace-shared-attachment-*")
	if err != nil {
		return 0, err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	digest, count, err := taskTraceTeamCopyAttachment(temp, io.LimitReader(source, info.Size()+1))
	if err != nil {
		return 0, err
	}
	if digest != shared.ID || count != uint64(info.Size()) {
		return 0, integrityError()
	}
	if taskTraceSameBlob(path, info) {
		taskTraceRememberBlob(path, digest, info)
	}
	if _, err := temp.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	attachment := &TaskAttachment{TaskID: taskID}
	if err := attachment.NewAttachment(s, temp, shared.Name, count, a); err != nil {
		return 0, err
	}
	return attachment.ID, nil
}

// A user can delete an attachment and upload the same bytes under a new
// numeric ID. Keep a valid existing ID when there are duplicates, otherwise
// select a real, deterministic replacement from the freshly hashed rows.
// A missing digest alone is not a deletion: private attachments may be
// temporarily omitted while their permissions are revoked.
func taskTraceTeamRefreshAttachmentBindings(binding *TaskTraceTeamBinding, node string, rows []TaskTraceTeamAttachment) []TaskTraceTeamAttachment {
	selected := make(map[string]TaskTraceTeamAttachment, len(rows))
	present := make(map[int64]bool, len(rows))
	for _, row := range rows {
		present[row.SourceAttachmentID] = true
		key := taskTraceTeamLocalAttachmentKey(node, row.ID)
		previous := binding.LocalAttachments[key]
		best, ok := selected[key]
		if !ok || row.SourceAttachmentID == previous || (best.SourceAttachmentID != previous && row.SourceAttachmentID < best.SourceAttachmentID) {
			selected[key] = row
		}
	}
	for key, row := range selected {
		if old := binding.LocalAttachments[key]; old > 0 && !present[old] {
			// Keep the old source URL translatable during this merge. An
			// earlier progress report may still refer to it. This metadata
			// does not create or upload another copy of the attachment.
			alias := row
			alias.SourceAttachmentID = old
			alias.localSource = nil
			rows = append(rows, alias)
		}
		binding.LocalAttachments[key] = row.SourceAttachmentID
	}
	return rows
}

// The binding index is a cache, not evidence that a local file still exists.
// Check task ownership too, so an ID from a restored database cannot silently
// point at a different task. Include restricted rows: restoring permission
// must reuse those attachments rather than create duplicates.
func taskTraceTeamMissingAttachments(s *xorm.Session, binding *TaskTraceTeamBinding, held taskTraceRestrictedFiles) (map[string]map[string]int64, error) {
	ids := make([]int64, 0, len(binding.LocalAttachments))
	for _, id := range binding.LocalAttachments {
		ids = append(ids, id)
	}
	tasks := make(map[int64]int64, len(ids))
	restricted := map[int64]bool{}
	for batch := range slices.Chunk(ids, 500) {
		var rows []TaskAttachment
		if err := s.Cols("id", "task_id", "task_trace_restricted").In("id", batch).Find(&rows); err != nil {
			return nil, err
		}
		for _, row := range rows {
			tasks[row.ID] = row.TaskID
			if row.TaskTraceRestricted {
				restricted[row.ID] = true
			}
		}
	}
	missing := map[string]map[string]int64{}
	for key, id := range binding.LocalAttachments {
		node, hash, ok := strings.Cut(key, ":")
		if ok && binding.NodeTasks[node] != 0 && tasks[id] != binding.NodeTasks[node] {
			if missing[node] == nil {
				missing[node] = map[string]int64{}
			}
			missing[node][hash] = id
		} else if ok && restricted[id] && held != nil {
			if held[node] == nil {
				held[node] = map[string]bool{}
			}
			held[node][hash] = true
		}
	}
	return missing, nil
}

type taskTraceTeamCommentProjection struct {
	manifest      *TaskTraceTeamManifest
	replacements  map[string]string
	revertedTimes map[string]time.Time
}

func taskTraceTeamRegisterReplacement(replacements map[string]string, taskID, oldID, newID int64) {
	for _, version := range []string{"v1", "v2"} {
		prefix := fmt.Sprintf("/api/%s/tasks/%d/attachments/", version, taskID)
		replacements[prefix+strconv.FormatInt(oldID, 10)] = prefix + strconv.FormatInt(newID, 10)
	}
}

// Keep local paths in step with the sender-aware rewrite of incoming comments.
// Only a freshly hashed local row can establish a replacement. A peer can use
// the same numeric task and file IDs for entirely different data.
func taskTraceTeamLocalReplacements(taskID int64, rows []TaskTraceTeamAttachment) map[string]string {
	replacements := map[string]string{}
	var current map[string]int64
	for _, row := range rows {
		if row.localSource != nil || row.SourceTaskID != taskID {
			continue
		}
		if current == nil {
			current = map[string]int64{}
			for _, fresh := range rows {
				if fresh.localSource != nil && fresh.SourceTaskID == taskID && (current[fresh.ID] == 0 || fresh.SourceAttachmentID < current[fresh.ID]) {
					current[fresh.ID] = fresh.SourceAttachmentID
				}
			}
		}
		if id := current[row.ID]; id > 0 && id != row.SourceAttachmentID {
			taskTraceTeamRegisterReplacement(replacements, taskID, row.SourceAttachmentID, id)
		}
	}
	return replacements
}

// The sender may delete its local copy before anyone else has downloaded
// the publication. Its last snapshot is then the only source URL map left.
// Keep just that metadata until the regular permission checks and merged
// reference check decide whether to import a replacement. Never republish
// an absent standalone file or confuse another device's local numbers.
func taskTraceTeamRetainReferencedAttachments(binding *TaskTraceTeamBinding, current, previous *TaskTraceTeamSnapshot) {
	if previous == nil || len(binding.LocalAttachments) == 0 {
		return
	}
	prior := taskTraceTeamTaskMap(*previous)
	for i := range current.Tasks {
		task := &current.Tasks[i]
		node := task.NodeID
		old := prior[node].Attachments
		if len(old) == 0 {
			continue
		}
		present := make(map[int64]bool, len(task.Attachments))
		for _, file := range task.Attachments {
			present[file.SourceAttachmentID] = true
		}
		var refs map[string]bool
		for _, file := range old {
			id := file.SourceAttachmentID
			if id <= 0 || present[id] || file.SourceTaskID != binding.NodeTasks[node] ||
				binding.LocalAttachments[taskTraceTeamLocalAttachmentKey(node, file.ID)] != id {
				continue
			}
			if refs == nil {
				refs = taskTraceTeamLiveAttachmentRefs(*task)
			}
			if taskTraceTeamAttachmentReferenced(refs, file.ID, file.SourceTaskID, id) {
				file.localSource = nil
				task.Attachments = append(task.Attachments, file)
				present[id] = true
			}
		}
	}
}

func taskTraceTeamAttachmentReferenced(refs map[string]bool, digest string, taskID, id int64) bool {
	return refs["tasktrace-team-attachment:"+digest] ||
		refs[fmt.Sprintf("/api/v1/tasks/%d/attachments/%d", taskID, id)] ||
		refs[fmt.Sprintf("/api/v2/tasks/%d/attachments/%d", taskID, id)]
}

// Undo can bring a revision back while an offline device still has its
// archive record. Match the archive merge and ignore those stale records.
func taskTraceTeamArchivedAttachmentParents(task TaskTraceTeamTask) map[string]bool {
	if len(task.ProgressArchive) == 0 {
		return nil
	}
	live := map[string]bool{}
	for _, comment := range task.Comments {
		if !comment.Deleted {
			live[taskTraceArchiveCause(comment.ID)] = true
		}
	}
	retired := map[string]bool{}
	for cause, parents := range task.ProgressArchive {
		if !live[cause] && taskTraceValidArchiveHash(cause, 20) {
			for _, parent := range parents {
				retired[parent] = true
			}
		}
	}
	return retired
}

// Inspect the merged, permission-filtered content, never an arbitrary old
// snapshot. A deletion of a file and its note must not be undone just because
// an offline peer or a historical activity still has a reference.
func taskTraceTeamLiveAttachmentRefs(task TaskTraceTeamTask) map[string]bool {
	refs := map[string]bool{}
	record := func(body string) {
		for _, ref := range taskTraceTeamAttachmentReference.FindAllString(body, -1) {
			refs[ref] = true
		}
	}
	record(task.Description)
	record(task.Outstanding)
	retired := taskTraceTeamArchivedAttachmentParents(task)
	var daily []*TaskComment
	for _, comment := range task.Comments {
		if comment.Deleted || taskTraceActivityItem(comment.Body) != "" {
			continue
		}
		marker, marked := taskTraceTeamReadMarker(comment.Body)
		if marked {
			if _, day := taskTraceProgressVersionHeading(comment.Body); day != "" {
				daily = append(daily, &TaskComment{
					Comment:          comment.Body,
					Created:          comment.Created,
					ProgressArchived: retired[taskTraceArchiveParent(day, marker.Author, marker.ID)],
				})
				continue
			}
		}
		record(comment.Body)
	}
	// The merged daily view includes concurrent edits, but excludes older
	// revisions whose images the user removed. It expects newest first.
	slices.SortFunc(daily, func(a, b *TaskComment) int {
		if newerProgressVersion(a, b) {
			return -1
		}
		if newerProgressVersion(b, a) {
			return 1
		}
		return 0
	})
	for _, day := range taskTraceMarkdownDaily(daily) {
		record(day.body)
	}
	return refs
}

func taskTraceTeamRepairAttachments(s *xorm.Session, a web.Auth, binding *TaskTraceTeamBinding, task TaskTraceTeamTask, missing map[string]int64, replacements map[string]string) error {
	taskID := binding.NodeTasks[task.NodeID]
	// Deleted files can stay in the local ID index indefinitely. Only parse
	// revision history when a visible snapshot can supply a missing file.
	if len(missing) > 0 && slices.ContainsFunc(task.Attachments, func(file TaskTraceTeamAttachment) bool {
		return missing[file.ID] > 0
	}) {
		refs := taskTraceTeamLiveAttachmentRefs(task)
		for _, file := range task.Attachments {
			previous := missing[file.ID]
			if previous == 0 || !taskTraceTeamAttachmentReferenced(refs, file.ID, taskID, previous) {
				continue
			}
			id, err := taskTraceTeamImportAttachment(s, a, binding, taskID, file)
			if err != nil {
				return err
			}
			binding.LocalAttachments[taskTraceTeamLocalAttachmentKey(task.NodeID, file.ID)] = id
			taskTraceTeamRegisterReplacement(replacements, taskID, previous, id)
			delete(missing, file.ID)
		}
	}
	if len(replacements) > 0 {
		for i := range task.Comments {
			task.Comments[i].Body = taskTraceTeamReplaceAttachments(task.Comments[i].Body, replacements)
		}
	}
	return nil
}

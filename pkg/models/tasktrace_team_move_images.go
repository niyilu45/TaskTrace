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

package models

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"xorm.io/xorm"
)

// A published move can be undone after another replica downloaded the photo.
// Don't let removal of the last history entry turn a private copy into a public
// standalone attachment. Only copies this operation created are tracked.
func taskTraceMoveImagePrefix(key string) string {
	return "pic:" + taskTraceTeamVersion(key)[:40] + ":"
}
func (m *TaskTraceOutstandingMove) queueImageCopies(s *xorm.Session, key string) error {
	if len(m.createdFiles) == 0 {
		return nil
	}
	var links []TaskAttachment
	if err := s.Where("task_id = ?", m.TargetTaskID).In("file_id", m.createdFiles).Find(&links); err != nil {
		return err
	}
	for _, link := range links {
		id := taskTraceMoveImagePrefix(key) + strconv.FormatInt(link.ID, 10)
		if _, err := s.Insert(&TaskTraceTeamSyncCheckpoint{ID: id, Generation: strconv.FormatInt(m.TargetTaskID, 10)}); err != nil {
			return err
		}
	}
	return nil
}

func (m *taskTraceItemTransfer) loadImageCopies(s *xorm.Session, tasks map[string]TaskTraceTeamTask) error {
	prefix := taskTraceMoveImagePrefix(m.key)
	var rows []TaskTraceTeamSyncCheckpoint
	if err := s.Where("id LIKE ?", prefix+"%").Find(&rows); err != nil || len(rows) == 0 {
		return err
	}
	created := make(map[string]string, len(rows))
	for _, row := range rows {
		created[row.ID[len(prefix):]] = row.Generation
	}
	m.copies = map[string]string{}
	for _, node := range m.destinations() {
		for _, f := range tasks[node].Attachments {
			if created[strconv.FormatInt(f.SourceAttachmentID, 10)] == strconv.FormatInt(f.SourceTaskID, 10) {
				key := taskTraceTeamPermissionKey(node, m.id)
				m.copies["move-photo:"+f.ID+":"+taskTraceTeamVersion(key)] = key
			}
		}
	}
	return nil
}

func (m *taskTraceItemTransfer) rememberImageCopies(manifest *TaskTraceTeamManifest) bool {
	if len(m.copies) == 0 {
		return false
	}
	if manifest.AcceptedFields == nil {
		manifest.AcceptedFields = map[string]string{}
	}
	changed := false
	for key, scope := range m.copies {
		if manifest.AcceptedFields[key] != scope {
			manifest.AcceptedFields[key] = scope
			changed = true
		}
	}
	return changed
}

func taskTraceHideMovedCopies(manifest *TaskTraceTeamManifest, actor string, hidden taskTraceRestrictedFiles) {
	for key, scope := range manifest.AcceptedFields {
		suffix, ok := strings.CutPrefix(key, "move-photo:")
		if !ok {
			continue
		}
		node, id, ok := strings.Cut(scope, taskTraceTeamOutstandingPermissionSeparator)
		if !ok || taskTraceTeamCan(manifest, node, id, actor, false) {
			continue
		}
		digest, _, ok := strings.Cut(suffix, ":")
		if ok {
			hidden.record(node, "tasktrace-team-attachment:"+digest)
		}
	}
}

// A moved photo can reuse a file already published independently on the
// destination. Local IDs identify that file only on the publishing device.
// Recipients verify the portable metadata, scoped to the one moved item.
const taskTraceReusedImagePrefix = "move-reuse:"

func taskTraceReusedImageKey(share, scope string, file TaskTraceTeamAttachment) string {
	return taskTraceReusedImagePrefix + file.ID + ":" + taskTraceTeamVersion(fmt.Sprintf("%q/%q/%q/%q/%d",
		share, scope, file.Name, file.Mime, file.Size))
}

// Only certify the actual link reused by the move. An upload staged during
// this sync, an old URL alias or a file belonging to another restricted item
// is not evidence of a standalone attachment.
func taskTracePlanIndependentMoveFiles(moves []taskTraceItemTransfer, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, local TaskTraceTeamSnapshot, previous *TaskTraceTeamSnapshot) {
	if len(moves) == 0 || local.DeviceID == "" || local.ShareID == "" || local.ShareID != manifest.ShareID ||
		binding.RootTaskID <= 0 || binding.NodeTasks[manifest.RootNode] != binding.RootTaskID ||
		!taskTraceReconnectIdentity(previous, binding, local.Actor, local.DeviceID) ||
		binding.LastSnapshotHash == "" || taskTraceTeamSnapshotHash(*previous) != binding.LastSnapshotHash {
		return
	}
	prior, current := taskTraceTeamTaskMap(*previous), taskTraceTeamTaskMap(local)
	for i := range moves {
		move := &moves[i]
		for _, node := range move.destinations() {
			old, known := prior[node]
			base, shared := manifest.Base[node]
			task := current[node]
			if !known || !shared || len(old.Attachments) == 0 || move.id == "" || binding.DeniedRead[node] {
				continue
			}
			move.recordIndependentFiles(manifest, task, old, binding.NodeTasks[node], base, previous.Base[node], binding.Base[node])
		}
	}
}

func (m *taskTraceItemTransfer) recordIndependentFiles(manifest *TaskTraceTeamManifest, task, old TaskTraceTeamTask, taskID int64, bases ...TaskTraceTeamBase) {
	node := task.NodeID
	refs := taskTraceRestrictedFiles{}
	record := func(body string) {
		refs.record(node, taskTraceTeamCanonicalAttachmentPaths(body, old.Attachments))
	}
	record(old.Description)
	record(old.Outstanding)
	for _, activity := range old.Comments {
		record(activity.Body)
	}
	for _, state := range bases {
		record(state.Description)
		record(state.Outstanding)
	}
	urls := taskTraceTeamAttachmentReference.FindAllString(taskTraceTeamFieldValue(task, "outstanding:"+m.id), -1)
	for _, comment := range task.Comments {
		if taskTraceActivityItem(comment.Body) == m.id {
			urls = append(urls, taskTraceTeamAttachmentReference.FindAllString(comment.Body, -1)...)
		}
	}

	scope := taskTraceTeamPermissionKey(node, m.id)
	for _, file := range task.Attachments {
		if file.localSource == nil || file.ID == "" || file.SourceAttachmentID <= 0 || file.SourceTaskID <= 0 ||
			file.SourceTaskID != taskID || refs[node][file.ID] {
			continue
		}
		path := fmt.Sprintf("/tasks/%d/attachments/%d", file.SourceTaskID, file.SourceAttachmentID)
		if !slices.Contains(urls, "/api/v1"+path) && !slices.Contains(urls, "/api/v2"+path) {
			continue
		}
		file.localSource = nil
		if !slices.Contains(old.Attachments, file) || taskTraceWasMoveCopy(manifest, m, node, file.ID) {
			continue
		}
		if m.copies == nil {
			m.copies = map[string]string{}
		}
		m.copies[taskTraceReusedImageKey(manifest.ShareID, scope, file)] = scope
	}
}

func taskTraceWasMoveCopy(manifest *TaskTraceTeamManifest, move *taskTraceItemTransfer, node, digest string) bool {
	prefix := "move-photo:" + digest + ":"
	for _, records := range []map[string]string{manifest.AcceptedFields, move.copies} {
		for key, scope := range records {
			if strings.HasPrefix(key, prefix) && strings.HasPrefix(scope, node+taskTraceTeamOutstandingPermissionSeparator) {
				return true
			}
		}
	}
	return false
}

// Resolve receipts only against metadata that is still being published.
// Stale route projections may include the source's private filename for the
// same bytes. Do not offer that variant to the attachment importer.
func taskTraceReusedMoveFiles(snapshots []TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest, actor string, moved map[string]string) (taskTraceRestrictedFiles, map[string]map[string]TaskTraceTeamAttachment) {
	type link struct{ node, digest string }
	candidates := map[link][]string{}
	for key, scope := range manifest.AcceptedFields {
		suffix, ok := strings.CutPrefix(key, taskTraceReusedImagePrefix)
		if !ok {
			continue
		}
		node, id, item := strings.Cut(scope, taskTraceTeamOutstandingPermissionSeparator)
		if !item || !taskTraceTeamCan(manifest, node, "", actor, false) || (moved[scope] == "" && taskTraceTeamCan(manifest, node, id, actor, false)) {
			continue
		}
		digest, _, _ := strings.Cut(suffix, ":")
		k := link{node, digest}
		candidates[k] = append(candidates[k], scope)
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	allowed := taskTraceRestrictedFiles{}
	files := map[string]map[string]TaskTraceTeamAttachment{}
	for _, snapshot := range snapshots {
		for _, task := range snapshot.Tasks {
			for _, file := range task.Attachments {
				for _, scope := range candidates[link{task.NodeID, file.ID}] {
					if manifest.AcceptedFields[taskTraceReusedImageKey(manifest.ShareID, scope, file)] != scope {
						continue
					}
					if files[task.NodeID] == nil {
						files[task.NodeID] = map[string]TaskTraceTeamAttachment{}
					}
					files[task.NodeID][file.ID] = file
					allowed.record(scope, "tasktrace-team-attachment:"+file.ID)
				}
			}
		}
	}
	return allowed, files
}

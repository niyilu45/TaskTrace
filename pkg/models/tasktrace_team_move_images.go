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

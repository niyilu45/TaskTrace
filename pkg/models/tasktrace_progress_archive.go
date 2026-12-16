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
	"sort"
	"strconv"
	"strings"

	"xorm.io/xorm"
)

// A deleted daily revision used to be the only evidence that its parents
// were superseded. Keep that evidence separate from the original comments.
// Keys identify the deletion, values identify its ancestors by author, date
// and shared id. No comment text, attachment path or local row id travels.
type taskTraceProgressArchive map[string][]string

func taskTraceArchivePrefix(task int64) string {
	return fmt.Sprintf("pa:%016x:", task)
}

func taskTraceArchiveCause(id string) string {
	return taskTraceTeamVersion(id)[:20]
}

func taskTraceArchiveParent(day, author, id string) string {
	return taskTraceTeamVersion(day + "\x00" + taskTraceTeamProfileKey(author) + "\x00" + id)[:32]
}

func taskTraceArchiveKey(task int64, cause, parent string) string {
	return taskTraceArchivePrefix(task) + cause + ":" + parent[:23]
}

func taskTraceValidArchiveHash(value string, size int) bool {
	return len(value) == size && strings.Trim(value, "0123456789abcdef") == ""
}

// Undoing a creation retires the save ID but must leave its parents visible.
// A permission projection or a missing row is never an explicit removal.
func taskTraceRecordProgressRemoval(s *xorm.Session, taskID int64, body string, archiveParents bool) error {
	if !taskTraceTeamEnabled() {
		return nil
	}
	marker, marked := taskTraceTeamReadMarker(body)
	if !marked || marker.Author == "" {
		return nil
	}
	heading, day := taskTraceProgressVersionHeading(body)
	if day == "" {
		return nil
	}
	shared, err := taskTraceCommentOnTeamTask(s, taskID)
	if err != nil || !shared {
		return err
	}
	removed := TaskTraceTeamComment{
		ID:      marker.ID,
		Deleted: true,
	}
	if err = taskTraceRememberCommentDeletes(s, taskID, []TaskTraceTeamComment{removed}); err != nil {
		return err
	}
	if !archiveParents {
		return nil
	}
	parents := taskTraceParentVersions(heading)
	if len(parents) == 0 {
		return nil
	}
	return taskTraceArchiveProgressParents(s, taskID, taskTraceRevision{
		day:     day,
		author:  marker.Author,
		id:      marker.ID,
		parents: parents,
	})
}

func taskTraceArchiveProgressParents(s *xorm.Session, taskID int64, current taskTraceRevision) error {
	var rows []*TaskComment
	if err := s.Where("task_id = ?", taskID).Find(&rows); err != nil {
		return err
	}
	index := taskTraceRevisionIndex{}
	for _, row := range rows {
		m, ok := taskTraceTeamReadMarker(row.Comment)
		if !ok {
			continue
		}
		h, date := taskTraceProgressVersionHeading(row.Comment)
		if date != current.day || !taskTraceTeamMembersEqual(m.Author, current.author) {
			continue
		}
		index[m.ID] = taskTraceRevision{row, date, m.Author, m.ID, taskTraceParentVersions(h)}
	}
	parents := []string{}
	for id := range index.ancestors(current) {
		if _, ok := index[id]; ok {
			parents = append(parents, taskTraceArchiveParent(current.day, current.author, id))
		}
	}
	if len(parents) == 0 {
		return nil
	}
	return taskTraceMergeProgressArchive(s, taskID, taskTraceProgressArchive{taskTraceArchiveCause(current.id): parents}, nil)
}

// Batch-load for history pages and sync, never query once per comment.
func taskTraceReadProgressArchives(s *xorm.Session, taskID int64) (map[int64]taskTraceProgressArchive, error) {
	prefix := "pa:"
	if taskID != 0 {
		prefix = taskTraceArchivePrefix(taskID)
	}
	var records []TaskTraceTeamSyncCheckpoint
	// Use the checkpoint primary key even when LIKE is case-insensitive
	// (the default SQLite collation for LIKE cannot use this index).
	if err := s.Where("id >= ? AND id < ?", prefix, prefix+"g").Find(&records); err != nil {
		return nil, err
	}
	result := map[int64]taskTraceProgressArchive{}
	for _, record := range records {
		if len(record.ID) != 64 || record.ID[19] != ':' || record.ID[40] != ':' || !taskTraceValidArchiveHash(record.Generation, 32) {
			continue
		}
		task, err := strconv.ParseInt(record.ID[3:19], 16, 64)
		if err != nil || task <= 0 {
			continue
		}
		if result[task] == nil {
			result[task] = taskTraceProgressArchive{}
		}
		cause := record.ID[20:40]
		result[task][cause] = append(result[task][cause], record.Generation)
	}
	for _, archive := range result {
		for _, parents := range archive {
			sort.Strings(parents)
		}
	}
	return result, nil
}

func taskTraceMarkArchivedProgress(s *xorm.Session, rows []*TaskComment) error {
	if !taskTraceTeamEnabled() || len(rows) == 0 {
		return nil
	}
	task := rows[0].TaskID
	hasMarkers := false
	for _, row := range rows {
		row.ProgressArchived = false
		if row.TaskID != task {
			task = 0
		}
		hasMarkers = hasMarkers || strings.Contains(row.Comment, "<!--tasktrace-team:")
	}
	if !hasMarkers {
		return nil
	}
	archives, err := taskTraceReadProgressArchives(s, task)
	if err != nil || len(archives) == 0 {
		return err
	}
	retired := map[int64]map[string]bool{}
	for task, archive := range archives {
		retired[task] = map[string]bool{}
		for _, parents := range archive {
			for _, parent := range parents {
				retired[task][parent] = true
			}
		}
	}
	for _, row := range rows {
		if retired[row.TaskID] == nil {
			continue
		}
		marker, ok := taskTraceTeamReadMarker(row.Comment)
		if !ok {
			continue
		}
		if _, day := taskTraceProgressVersionHeading(row.Comment); day != "" {
			row.ProgressArchived = retired[row.TaskID][taskTraceArchiveParent(day, marker.Author, marker.ID)]
		}
	}
	return nil
}

func taskTraceUndoProgressArchive(s *xorm.Session, tc *TaskComment) error {
	if !taskTraceTeamEnabled() || !strings.Contains(tc.Comment, "data-tasktrace-team-merged") {
		return nil
	}
	marker, ok := taskTraceTeamReadMarker(tc.Comment)
	if !ok {
		return nil
	}
	_, err := s.Where("id LIKE ?", taskTraceArchivePrefix(tc.TaskID)+taskTraceArchiveCause(marker.ID)+":%").Delete(&TaskTraceTeamSyncCheckpoint{})
	return err
}

// Ignore a stale archive received after the corresponding revision has
// already been restored. Other deletions may still retire the same parent.
func taskTraceMergeProgressArchive(s *xorm.Session, taskID int64, archive taskTraceProgressArchive, comments []TaskTraceTeamComment) error {
	if err := taskTraceRememberCommentDeletes(s, taskID, comments); err != nil {
		return err
	}
	if len(archive) == 0 {
		return nil
	}
	known, err := taskTraceReadProgressArchives(s, taskID)
	if err != nil {
		return err
	}
	live := map[string]bool{}
	for _, row := range comments {
		if !row.Deleted {
			live[taskTraceArchiveCause(row.ID)] = true
		}
	}
	for cause, parents := range archive {
		if !taskTraceValidArchiveHash(cause, 20) {
			continue
		}
		if live[cause] {
			if len(known[taskID][cause]) != 0 {
				if _, err = s.Where("id LIKE ?", taskTraceArchivePrefix(taskID)+cause+":%").Delete(&TaskTraceTeamSyncCheckpoint{}); err != nil {
					return err
				}
			}
			continue
		}
		seen := map[string]bool{}
		for _, parent := range known[taskID][cause] {
			seen[parent] = true
		}
		for _, parent := range parents {
			if seen[parent] || !taskTraceValidArchiveHash(parent, 32) {
				continue
			}
			seen[parent] = true
			key := taskTraceArchiveKey(taskID, cause, parent)
			if _, err = s.Insert(&TaskTraceTeamSyncCheckpoint{ID: key, Generation: parent}); err != nil {
				return err
			}
		}
	}
	return nil
}

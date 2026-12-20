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

	"xorm.io/xorm"
)

// A retry of the first save has a valid empty-day digest even after deletion.
// Keep only the task and a hash of the operation ID, never the comment body.
func taskTraceProgressReplayPrefix(taskID int64) string {
	return fmt.Sprintf("pr:%016x:", taskID)
}

func taskTraceProgressReplayKey(taskID int64, id string) string {
	return taskTraceProgressReplayPrefix(taskID) + taskTraceTeamVersion(id)[:44]
}

func taskTraceCheckProgressReplay(s *xorm.Session, taskID int64, id string) error {
	if !taskTraceTeamEnabled() {
		return nil
	}
	key := taskTraceProgressReplayKey(taskID, id)
	found, err := s.ID(key).Exist(&TaskTraceTeamSyncCheckpoint{})
	if err != nil || !found {
		return err
	}
	shared, err := taskTraceCommentOnTeamTask(s, taskID)
	if err != nil || !shared {
		return err
	}
	return errTaskTraceCommentConflict{}
}

// Use a single indexed range read, not a query per historical deletion.
func taskTraceKnownCommentDeletes(s *xorm.Session, taskID int64) ([]TaskTraceTeamSyncCheckpoint, error) {
	prefix := taskTraceProgressReplayPrefix(taskID)
	var known []TaskTraceTeamSyncCheckpoint
	if err := s.Where("id >= ? AND id < ?", prefix, prefix+"g").Find(&known); err != nil {
		return nil, fmt.Errorf("read deleted comment identities: %w", err)
	}
	return known, nil
}

// Remote tombstones no longer have bodies. Remember their IDs locally, without
// creating parent archives or transmitting this replay guard to other devices.
func taskTraceRememberCommentDeletes(s *xorm.Session, taskID int64, comments []TaskTraceTeamComment) error {
	removed := map[string]string{}
	for _, c := range comments {
		if c.Deleted && c.ID != "" {
			removed[taskTraceProgressReplayKey(taskID, c.ID)] = taskTraceUnscopedDelete
		}
	}
	return taskTraceStoreCommentDeletes(s, taskID, removed)
}

const taskTraceUnscopedDelete = "removed"

// A local deletion carries the author/day/ID hash. A bodyless sync event
// must never downgrade it to an unscoped replay guard.
func taskTraceStoreCommentDeletes(s *xorm.Session, taskID int64, removed map[string]string) error {
	if len(removed) == 0 {
		return nil
	}
	known, err := taskTraceKnownCommentDeletes(s, taskID)
	if err != nil {
		return err
	}
	for _, row := range known {
		if scope, ok := removed[row.ID]; ok && scope != taskTraceUnscopedDelete && scope != row.Generation {
			row.Generation = scope
			if _, err := s.ID(row.ID).Cols("generation").Update(&row); err != nil {
				return fmt.Errorf("scope deleted progress identity: %w", err)
			}
		}
		delete(removed, row.ID)
	}
	for key, scope := range removed {
		if _, err := s.Insert(&TaskTraceTeamSyncCheckpoint{
			ID:         key,
			Generation: scope,
		}); err != nil {
			return fmt.Errorf("remember deleted comment identity: %w", err)
		}
	}
	return nil
}

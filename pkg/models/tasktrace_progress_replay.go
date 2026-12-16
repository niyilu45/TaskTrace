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

func taskTraceCheckProgressReplay(s *xorm.Session, taskID int64, id string) error {
	if !taskTraceTeamEnabled() {
		return nil
	}
	key := taskTraceProgressReplayPrefix(taskID) + taskTraceTeamVersion(id)[:44]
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

// Remote tombstones no longer have bodies. Remember their IDs locally, without
// creating parent archives or transmitting this replay guard to other devices.
func taskTraceRememberCommentDeletes(s *xorm.Session, taskID int64, comments []TaskTraceTeamComment) error {
	prefix := taskTraceProgressReplayPrefix(taskID)
	removed := map[string]bool{}
	for _, c := range comments {
		if c.Deleted && c.ID != "" {
			removed[prefix+taskTraceTeamVersion(c.ID)[:44]] = true
		}
	}
	if len(removed) == 0 {
		return nil
	}
	// Use a single indexed range read, not a query per historical deletion.
	var known []TaskTraceTeamSyncCheckpoint
	if err := s.Where("id >= ? AND id < ?", prefix, prefix+"g").Find(&known); err != nil {
		return fmt.Errorf("read deleted comment identities: %w", err)
	}
	for _, row := range known {
		delete(removed, row.ID)
	}
	for key := range removed {
		if _, err := s.Insert(&TaskTraceTeamSyncCheckpoint{
			ID:         key,
			Generation: "removed",
		}); err != nil {
			return fmt.Errorf("remember deleted comment identity: %w", err)
		}
	}
	return nil
}

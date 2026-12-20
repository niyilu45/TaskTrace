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
	"path/filepath"
	"slices"
	"strings"
	"time"

	"xorm.io/xorm"
)

// Kept in the local binding only. A temporary write failure for one
// recipient must not prevent publishing the edit or resend it to everyone.
type taskTracePendingNotice struct {
	Notice  TaskTraceTeamNotification `json:"notice"`
	Members []string                  `json:"members"`
}

func (binding *TaskTraceTeamBinding) noticeChanges(previous *TaskTraceTeamSnapshot, current TaskTraceTeamSnapshot, actor string) []taskTraceTeamProgressChange {
	if !binding.Notify || binding.LastSnapshotHash == "" {
		return nil
	}
	changes := taskTraceTeamProgressChanges(previous, current, actor)
	return slices.DeleteFunc(changes, func(change taskTraceTeamProgressChange) bool {
		digest := binding.ImportedNotices[change.NodeID][change.Comment.ID]
		return digest != "" && digest == taskTraceTeamTokenHash(taskTraceTeamCommentContent(change.Comment.Body))
	})
}

func taskTraceTeamPublishNotices(s *xorm.Session, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, device, actor string, changes []taskTraceTeamProgressChange, published TaskTraceTeamSnapshot, suspended, delivered map[string]bool) map[string]bool {
	pending := binding.PendingNotices
	binding.PendingNotices = nil
	if !binding.Notify || binding.LastSnapshotHash == "" {
		return nil
	}
	for _, change := range changes {
		if suspended[change.NodeID] {
			continue
		}
		created := change.Comment.Updated
		if created.IsZero() {
			created = change.Comment.Created
		}
		if created.IsZero() {
			created = time.Now().UTC()
		}
		pending = append(pending, taskTracePendingNotice{
			Members: binding.Members,
			Notice: TaskTraceTeamNotification{
				ID:              taskTraceTeamLocalNoticeID(s, binding, device, actor, &change),
				ShareID:         binding.ShareID,
				Actor:           actor,
				TaskTitle:       change.TaskTitle,
				NodeID:          change.NodeID,
				SharedCommentID: change.Comment.ID,
				OutstandingID:   taskTraceActivityItem(change.Comment.Body),
				Created:         created.UTC(),
			},
		})
	}
	if len(pending) == 0 {
		return nil
	}
	// The local diff identifies the sender, but a concurrent deletion can
	// win the merge. Drop both fresh edits and undelivered retries for it.
	type target struct{ node, comment string }
	removed := map[target]bool{}
	for _, task := range published.Tasks {
		for _, row := range task.Comments {
			if row.Deleted && row.ID != "" {
				removed[target{task.NodeID, row.ID}] = true
			}
		}
	}
	// Record only this batch's successful deliveries. A recipient can
	// clear the inbox before a sender retries a rolled-back sync, so a
	// missing file is not evidence that the notification was never sent.
	receipts := make(map[string]bool)
	seen := make(map[string]bool)
	for _, entry := range pending {
		n := entry.Notice
		if suspended[n.NodeID] || !taskTraceTeamMembersEqual(n.Actor, actor) || n.ShareID != binding.ShareID || taskTraceTeamTaskDeleted(binding, n.NodeID) {
			continue
		}
		if removed[target{n.NodeID, n.SharedCommentID}] {
			continue
		}
		n.Avatar = published.Avatar
		var failed []string
		for _, member := range entry.Members {
			if taskTraceTeamMembersEqual(member, actor) || !slices.Contains(binding.Members, member) ||
				!taskTraceTeamCan(manifest, n.NodeID, "", member, false) ||
				(n.OutstandingID != "" && !taskTraceTeamCan(manifest, n.NodeID, n.OutstandingID, member, false)) {
				continue
			}
			key := n.ID + "/" + strings.ToLower(member)
			if seen[key] {
				continue
			}
			seen[key] = true
			if !delivered[key] {
				path := filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "notifications", strings.ToLower(member), n.ID+".json")
				if err := taskTraceTeamWriteJSON(path, &n); err != nil {
					failed = append(failed, member)
					continue
				}
			}
			receipts[key] = true
		}
		if len(failed) != 0 {
			entry.Members = failed
			binding.PendingNotices = append(binding.PendingNotices, entry)
		}
	}
	return receipts
}

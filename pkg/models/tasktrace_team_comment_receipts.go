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
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
)

// The ACL may change between publication and another device's next pull.
// Keep one receipt per event, including tombstones. Never authorize a whole
// device or a timestamp range: a read-only copy can acquire new local rows.
func taskTraceCommentGrant(share, actor, node string) string {
	return taskTraceTeamVersion(fmt.Sprintf("%q/%q/%q", share, taskTraceTeamProfileKey(actor), node))
}

func taskTraceCommentReceipt(group, device, id string) string {
	return group + ":" + taskTraceTeamVersion(fmt.Sprintf("%q/%q", device, id))
}

func taskTracePublishedCommentDigest(comment TaskTraceTeamComment, files []TaskTraceTeamAttachment) string {
	// Bind local attachment numbers to the actual content hashes. A revoked
	// writer must not be able to substitute a different image at the same URL.
	comment.Body = taskTraceTeamCanonicalAttachmentPaths(comment.Body, files)
	data, err := json.Marshal(comment)
	if err != nil {
		return ""
	}
	return taskTraceTeamVersion(string(data))
}

func taskTraceChangedCommentGrants(previous, next *TaskTraceTeamManifest) (map[string]bool, bool) {
	changed := map[string]bool{}
	var downgrade bool
	for _, source := range []*TaskTraceTeamManifest{previous, next} {
		for node, permissions := range source.Permissions {
			if strings.Contains(node, taskTraceTeamOutstandingPermissionSeparator) {
				continue
			}
			for _, permission := range permissions {
				if !permission.Write {
					continue
				}
				actor := permission.Username
				before := taskTraceTeamCan(previous, node, "", actor, true)
				if before != taskTraceTeamCan(next, node, "", actor, true) {
					changed[taskTraceCommentGrant(next.ShareID, actor, node)] = before
					downgrade = downgrade || before
				}
			}
		}
	}
	return changed, downgrade
}

// Called under the repository lock, before replacing the previous ACL. Only
// changes to task write grants require work; ordinary saves and changes to an
// individual checklist entry do not scan the snapshot directory.
func taskTraceRecordPublishedComments(path string, previous, next *TaskTraceTeamManifest) error {
	if previous.ShareID == "" || previous.ShareID != next.ShareID {
		return nil
	}
	changed, downgrade := taskTraceChangedCommentGrants(previous, next)
	if len(changed) == 0 {
		return nil
	}
	// Regranting and subsequent downgrades replace previous receipts; the
	// history of permission changes never accumulates in the manifest.
	receipts := maps.Clone(previous.AcceptedComments)
	for key := range receipts {
		group, _, _ := strings.Cut(key, ":")
		if _, reset := changed[group]; reset {
			delete(receipts, key)
		}
	}
	if downgrade {
		root := filepath.Join(filepath.Dir(path), "actors")
		err := filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
			if file == root && os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if entry.IsDir() || !strings.EqualFold(filepath.Ext(file), ".json") {
				return nil
			}
			var snapshot TaskTraceTeamSnapshot
			if err := taskTraceTeamReadJSON(file, &snapshot); err != nil {
				return err
			}
			if snapshot.ShareID != next.ShareID || snapshot.Schema != taskTraceTeamSchema || snapshot.DeviceID == "" {
				return nil
			}
			// A copied snapshot in a different device slot is not a publication.
			expected := taskTraceTeamSnapshotPath(&TaskTraceTeamBinding{}, snapshot.Actor, snapshot.DeviceID)
			if filepath.Base(file) != snapshot.DeviceID+".json" ||
				filepath.Dir(filepath.Dir(file)) != root ||
				filepath.Base(filepath.Dir(file)) != filepath.Base(filepath.Dir(expected)) {
				return nil
			}
			for _, task := range snapshot.Tasks {
				group := taskTraceCommentGrant(next.ShareID, snapshot.Actor, task.NodeID)
				if !changed[group] {
					continue
				}
				for _, comment := range task.Comments {
					digest := taskTracePublishedCommentDigest(comment, task.Attachments)
					if comment.ID == "" || digest == "" {
						continue
					}
					if receipts == nil {
						receipts = map[string]string{}
					}
					receipts[taskTraceCommentReceipt(group, snapshot.DeviceID, comment.ID)] = digest
				}
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("preserve published comments before changing access: %w", err)
		}
	}
	if len(receipts) == 0 {
		receipts = nil
	}
	next.AcceptedComments = receipts
	return nil
}

func taskTraceAcceptedComments(manifest *TaskTraceTeamManifest, snapshot TaskTraceTeamSnapshot, task TaskTraceTeamTask) []TaskTraceTeamComment {
	if len(manifest.AcceptedComments) == 0 || snapshot.ShareID != manifest.ShareID || snapshot.DeviceID == "" {
		return nil
	}
	group := taskTraceCommentGrant(snapshot.ShareID, snapshot.Actor, task.NodeID)
	var accepted []TaskTraceTeamComment
	for _, comment := range task.Comments {
		key := taskTraceCommentReceipt(group, snapshot.DeviceID, comment.ID)
		if saved := manifest.AcceptedComments[key]; saved != "" && saved == taskTracePublishedCommentDigest(comment, task.Attachments) {
			accepted = append(accepted, comment)
		}
	}
	return accepted
}

func taskTracePublishedCommentProjection(task TaskTraceTeamTask, base TaskTraceTeamBase, accepted []TaskTraceTeamComment) TaskTraceTeamTask {
	result := TaskTraceTeamTask{
		NodeID: task.NodeID, Title: base.Title, Description: base.Description, Done: base.Done,
		Status: base.Status, Outstanding: base.Outstanding, Comments: accepted,
	}
	if base.CompletionKnown {
		result.PercentDone = taskTraceCompletionPointer(base.PercentDone)
	}
	referenced := taskTraceRestrictedFiles{}
	for _, comment := range accepted {
		referenced.record(task.NodeID, taskTraceTeamCanonicalAttachmentPaths(comment.Body, task.Attachments))
	}
	for _, attachment := range task.Attachments {
		if referenced[task.NodeID][attachment.ID] {
			result.Attachments = append(result.Attachments, attachment)
		}
	}
	return result
}

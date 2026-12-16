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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"code.vikunja.io/api/pkg/files"
)

// Only consult the previous publication when a local row has lost its blob.
// No additional reads or hashing are needed on a healthy installation.
type taskTraceBlobRecovery struct {
	actor, device string
	manifest      *TaskTraceTeamManifest
	tasks         map[string]TaskTraceTeamTask
	hidden        taskTraceRestrictedFiles
}

func (r *taskTraceBlobRecovery) load(binding *TaskTraceTeamBinding) error {
	if r.tasks != nil {
		return nil
	}
	for _, name := range []string{binding.ShareID, r.device} {
		if name == "." || !filepath.IsLocal(name) || filepath.Base(name) != name {
			return errors.New("invalid team file recovery path")
		}
	}
	m := r.manifest
	if r.actor == "." || r.actor == ".." || r.actor == "" || m == nil || m.ShareID != binding.ShareID || m.TokenHash != taskTraceTeamTokenHash(binding.Secret) ||
		!taskTraceTeamMembersEqual(m.Owner, binding.Owner) || !taskTraceTeamContainsMember(m.Members, r.actor) ||
		binding.LastSnapshotHash == "" || binding.RootTaskID <= 0 || binding.NodeTasks[m.RootNode] != binding.RootTaskID {
		return errors.New("cannot verify team membership for file recovery")
	}
	previous, err := taskTraceTeamReadPublishedView(binding, r.actor, r.device)
	if err != nil {
		return err
	}
	if taskTraceTeamSnapshotHash(*previous) != binding.LastSnapshotHash {
		return errors.New("cannot verify the last committed attachment list")
	}
	r.tasks = taskTraceTeamTaskMap(*previous)
	r.hidden = taskTraceTeamFilterPrivateItems([]TaskTraceTeamSnapshot{*previous}, m, r.actor)
	return nil
}

// A revoked item's previous publication contains no files. A later grant can
// restore only the digest referenced by a readable, committed item on this
// same node, and only if its local attachment ID survived the revocation.
func (r *taskTraceBlobRecovery) restoredGrant(binding *TaskTraceTeamBinding, node string, attachment *TaskAttachment) TaskTraceTeamAttachment {
	items, _ := taskTraceTeamOutstandingItems(r.manifest.Base[node].Outstanding)
	for id, body := range items {
		if !taskTraceTeamCan(r.manifest, node, id, r.actor, false) {
			continue
		}
		for _, ref := range taskTraceTeamAttachmentReference.FindAllString(body, -1) {
			digest, ok := strings.CutPrefix(ref, "tasktrace-team-attachment:")
			if !ok || binding.LocalAttachments[taskTraceTeamLocalAttachmentKey(node, digest)] != attachment.ID {
				continue
			}
			return TaskTraceTeamAttachment{
				ID:                 digest,
				Name:               attachment.File.Name,
				Mime:               attachment.File.Mime,
				Size:               attachment.File.Size,
				SourceTaskID:       attachment.TaskID,
				SourceAttachmentID: attachment.ID,
			}
		}
	}
	return TaskTraceTeamAttachment{}
}

func (r *taskTraceBlobRecovery) recover(binding *TaskTraceTeamBinding, node string, attachment *TaskAttachment) (TaskTraceTeamAttachment, error) {
	if err := r.load(binding); err != nil {
		return TaskTraceTeamAttachment{}, err
	}
	if node == "" || binding.NodeTasks[node] != attachment.TaskID || attachment.TaskID <= 0 ||
		attachment.ID <= 0 || attachment.File == nil || attachment.FileID != attachment.File.ID {
		return TaskTraceTeamAttachment{}, errors.New("invalid local attachment identity")
	}
	var prior TaskTraceTeamAttachment
	for _, file := range r.tasks[node].Attachments {
		if file.SourceTaskID == attachment.TaskID && file.SourceAttachmentID == attachment.ID {
			prior = file
			break
		}
	}
	if prior.ID == "" {
		prior = r.restoredGrant(binding, node, attachment)
	}
	if prior.ID == "" || attachment.File.Size != prior.Size || attachment.File.Name != prior.Name ||
		binding.LocalAttachments[taskTraceTeamLocalAttachmentKey(node, prior.ID)] != attachment.ID {
		return TaskTraceTeamAttachment{}, errors.New("missing file has no verified team attachment")
	}
	if _, err := hex.DecodeString(prior.ID); len(prior.ID) != 2*sha256.Size || err != nil {
		return TaskTraceTeamAttachment{}, errors.New("invalid team attachment digest")
	}
	if attachment.TaskTraceRestricted || !taskTraceTeamCan(r.manifest, node, "", r.actor, false) || r.hidden[node][prior.ID] {
		// Keep the known reference, without reading or republishing any file,
		// so normal permission reconciliation can hide the item immediately.
		return prior, nil
	}
	if err := taskTraceRestoreSharedBlob(binding, prior.ID, attachment.File); err != nil {
		return TaskTraceTeamAttachment{}, fmt.Errorf("restore shared image: %w", err)
	}
	prior.localSource = attachment.File
	return prior, nil
}

func taskTraceRestoreSharedBlob(binding *TaskTraceTeamBinding, digest string, target *files.File) error {
	root, err := os.OpenRoot(binding.Repository)
	if err != nil {
		return err
	}
	defer root.Close()
	source, err := root.Open(filepath.Join("tasks", binding.ShareID, "attachments", digest))
	if err != nil {
		return err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() < 0 || uint64(info.Size()) != target.Size {
		return errors.New("shared file has unexpected size or type")
	}
	return target.RestoreMissing(source, digest)
}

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
	"io"
	"os"
	"path/filepath"
	"strings"

	"code.vikunja.io/api/pkg/files"
	"xorm.io/xorm"
)

// The attachment API creates a new ID for a replacement. Bytes changing
// under the same committed ID must never be published as a user edit.
type taskTraceBlobRecovery struct {
	actor, device string
	manifest      *TaskTraceTeamManifest
	previous      *TaskTraceTeamSnapshot
	sources       map[int64]string
	tasks         map[string]TaskTraceTeamTask
	hidden        taskTraceRestrictedFiles
}

// The primary index keeps only one ID for a given image. Keep the other
// local IDs too, so loss of an actor file immediately after editing cannot
// turn a damaged duplicate into a new upload. Never index imported aliases.
func (binding *TaskTraceTeamBinding) rememberDuplicateAttachments(snapshot TaskTraceTeamSnapshot) {
	binding.DuplicateAttachments = nil
	for _, task := range snapshot.Tasks {
		for _, file := range task.Attachments {
			key := taskTraceTeamLocalAttachmentKey(task.NodeID, file.ID)
			primary := binding.LocalAttachments[key]
			if file.localSource == nil || file.SourceTaskID != binding.NodeTasks[task.NodeID] ||
				file.SourceAttachmentID <= 0 || primary <= 0 || primary == file.SourceAttachmentID {
				continue
			}
			if binding.DuplicateAttachments == nil {
				binding.DuplicateAttachments = map[int64]string{}
			}
			binding.DuplicateAttachments[file.SourceAttachmentID] = key
		}
	}
}

func (r *taskTraceBlobRecovery) changed(binding *TaskTraceTeamBinding, node string, id int64, digest string) bool {
	key := taskTraceTeamLocalAttachmentKey(node, digest)
	if binding.LocalAttachments[key] == id {
		return false
	}
	// New uploads and duplicate sources miss the primary mapping. Index once
	// per snapshot, using prior metadata only to flag a possible mismatch.
	// Recovery must independently verify that publication and the binding.
	if r.sources == nil {
		r.sources = make(map[int64]string, len(binding.LocalAttachments))
		if r.previous != nil {
			for _, task := range r.previous.Tasks {
				for _, file := range task.Attachments {
					if file.SourceTaskID == binding.NodeTasks[task.NodeID] {
						r.sources[file.SourceAttachmentID] = taskTraceTeamLocalAttachmentKey(task.NodeID, file.ID)
					}
				}
			}
		}
		for localID, name := range binding.DuplicateAttachments {
			r.sources[localID] = name
		}
		for name, localID := range binding.LocalAttachments {
			r.sources[localID] = name
		}
	}
	old := r.sources[id]
	return old != key && strings.HasPrefix(old, node+":")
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
	// The actor file may be missing or have already been replaced by this
	// sync's provisional publication. Keep the verified pre-sync baseline.
	previous := r.previous
	if !taskTraceReconnectIdentity(previous, binding, r.actor, r.device) || taskTraceTeamSnapshotHash(*previous) != binding.LastSnapshotHash {
		var err error
		previous, err = taskTraceTeamReadPublishedView(binding, r.actor, r.device)
		switch {
		case errors.Is(err, os.ErrNotExist) && r.previous == nil:
			// No historical snapshot. Require an exact, still readable
			// item reference from the committed manifest in restoredGrant.
			previous = &TaskTraceTeamSnapshot{}
		case err != nil:
			return err
		case taskTraceTeamSnapshotHash(*previous) != binding.LastSnapshotHash:
			return errors.New("cannot verify the last committed attachment list")
		}
	}
	r.tasks = taskTraceTeamTaskMap(*previous)
	r.hidden = taskTraceTeamFilterPrivateItems([]TaskTraceTeamSnapshot{*previous}, m, r.actor)
	return nil
}

// A revoked item's previous publication contains no files. A later grant can
// restore only the digest referenced by a readable, committed item on this
// node or a readable item moved from that node. The original local ID
// must have survived the revocation.
func (r *taskTraceBlobRecovery) restoredGrant(binding *TaskTraceTeamBinding, node string, attachment *TaskAttachment) TaskTraceTeamAttachment {
	items, _ := taskTraceTeamOutstandingItems(r.manifest.Base[node].Outstanding)
	for _, route := range r.manifest.ItemRoutes {
		if route.From != node || route.To == node || route.Item == "" || items[route.Item] != "" ||
			!taskTraceTeamCan(r.manifest, route.To, "", r.actor, false) || !taskTraceTeamCan(r.manifest, route.To, route.Item, r.actor, false) {
			continue
		}
		if value := taskTraceTeamBaseValue(r.manifest.Base[route.To], route.field()); value != "" {
			if items == nil {
				items = map[string]string{}
			}
			items[route.Item] = value
		}
	}
	for id, body := range items {
		if !taskTraceTeamCan(r.manifest, node, id, r.actor, false) {
			continue
		}
		for _, ref := range taskTraceTeamAttachmentReference.FindAllString(body, -1) {
			digest, ok := strings.CutPrefix(ref, "tasktrace-team-attachment:")
			key := taskTraceTeamLocalAttachmentKey(node, digest)
			if !ok || (binding.LocalAttachments[key] != attachment.ID && binding.DuplicateAttachments[attachment.ID] != key) {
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

func (r *taskTraceBlobRecovery) matchesLocal(binding *TaskTraceTeamBinding, node string, prior TaskTraceTeamAttachment) bool {
	primary := binding.LocalAttachments[taskTraceTeamLocalAttachmentKey(node, prior.ID)]
	if primary <= 0 {
		return false
	}
	if primary == prior.SourceAttachmentID || binding.DuplicateAttachments[prior.SourceAttachmentID] == taskTraceTeamLocalAttachmentKey(node, prior.ID) {
		return true
	}
	// The binding indexes only one ID per digest. Accept another ID only if
	// the committed snapshot independently confirms both on the same task.
	for _, other := range r.tasks[node].Attachments {
		if other.SourceTaskID == prior.SourceTaskID && other.SourceAttachmentID == primary && other.ID == prior.ID {
			return true
		}
	}
	return false
}

func (r *taskTraceBlobRecovery) verifiedSource(binding *TaskTraceTeamBinding, node string, attachment *TaskAttachment) (TaskTraceTeamAttachment, error) {
	if err := r.load(binding); err != nil {
		return TaskTraceTeamAttachment{}, err
	}
	if node == "" || binding.NodeTasks[node] != attachment.TaskID || attachment.TaskID <= 0 ||
		attachment.ID <= 0 || attachment.FileID <= 0 || (attachment.File != nil && attachment.FileID != attachment.File.ID) {
		return TaskTraceTeamAttachment{}, errors.New("invalid local attachment identity")
	}
	var prior TaskTraceTeamAttachment
	for _, file := range r.tasks[node].Attachments {
		if file.SourceTaskID == attachment.TaskID && file.SourceAttachmentID == attachment.ID {
			prior = file
			break
		}
	}
	if prior.ID == "" && attachment.File != nil {
		prior = r.restoredGrant(binding, node, attachment)
	}
	if prior.ID == "" || (attachment.File != nil && (attachment.File.Size != prior.Size || attachment.File.Name != prior.Name)) ||
		!r.matchesLocal(binding, node, prior) {
		return TaskTraceTeamAttachment{}, errors.New("missing file has no verified team attachment")
	}
	if _, err := hex.DecodeString(prior.ID); len(prior.ID) != 2*sha256.Size || err != nil {
		return TaskTraceTeamAttachment{}, errors.New("invalid team attachment digest")
	}
	// A snapshot passed directly by the caller can contain local pointers.
	// Only attach a source after independently checking current access.
	prior.localSource = nil
	return prior, nil
}

func (r *taskTraceBlobRecovery) withheld(node string, attachment *TaskAttachment, digest string) bool {
	return attachment.TaskTraceRestricted || !taskTraceTeamCan(r.manifest, node, "", r.actor, false) || r.hidden[node][digest]
}

// An interrupted file restore can leave an attachment link without its files
// row. Rebuild that row only from this device's committed identity and exact
// bytes. Preserve both IDs so discussion, description and note links survive.
func (r *taskTraceBlobRecovery) recoverMetadata(s *xorm.Session, binding *TaskTraceTeamBinding, node string, attachment *TaskAttachment) (TaskTraceTeamAttachment, error) {
	prior, err := r.verifiedSource(binding, node, attachment)
	if err != nil || r.withheld(node, attachment, prior.ID) {
		return prior, err
	}
	if err := files.CheckSizeLimit(prior.Size); err != nil {
		return TaskTraceTeamAttachment{}, err
	}
	file := &files.File{
		ID: attachment.FileID, Name: prior.Name, Mime: prior.Mime, Size: prior.Size,
		Created: attachment.Created, CreatedByID: attachment.CreatedByID,
	}
	// A data import can reuse numeric IDs. An unrelated link or a different
	// local file must never be rebound or overwritten by this repair.
	other, err := s.Where("file_id = ? AND id <> ?", file.ID, attachment.ID).Exist(&TaskAttachment{})
	if err != nil {
		return TaskTraceTeamAttachment{}, err
	}
	if other {
		return TaskTraceTeamAttachment{}, errors.New("ambiguous local attachment record")
	}
	err = file.LoadFileByID()
	switch {
	case files.IsErrFileDoesNotExist(err):
		if err := taskTraceRestoreSharedBlob(binding, prior.ID, file, ""); err != nil {
			return TaskTraceTeamAttachment{}, err
		}
	case err != nil:
		return TaskTraceTeamAttachment{}, err
	default:
		digest, size, copyErr := taskTraceTeamCopyAttachment(io.Discard, file.File)
		if err := errors.Join(copyErr, file.File.Close()); err != nil {
			return TaskTraceTeamAttachment{}, err
		}
		file.File = nil
		if digest != prior.ID || size != prior.Size {
			return TaskTraceTeamAttachment{}, errors.New("unrecognized local attachment content")
		}
	}
	if _, err := s.NoAutoTime().Insert(file); err != nil {
		return TaskTraceTeamAttachment{}, err
	}
	prior.localSource = file
	return prior, nil
}

func (r *taskTraceBlobRecovery) recover(binding *TaskTraceTeamBinding, node string, attachment *TaskAttachment, observed string) (TaskTraceTeamAttachment, error) {
	prior, err := r.verifiedSource(binding, node, attachment)
	if err != nil {
		return TaskTraceTeamAttachment{}, err
	}
	if r.withheld(node, attachment, prior.ID) {
		// Keep the known reference, without reading or republishing any file,
		// so normal permission reconciliation can hide the item immediately.
		return prior, nil
	}
	if err := taskTraceRestoreSharedBlob(binding, prior.ID, attachment.File, observed); err != nil {
		return TaskTraceTeamAttachment{}, fmt.Errorf("restore shared image: %w", err)
	}
	prior.localSource = attachment.File
	return prior, nil
}

func taskTraceRestoreSharedBlob(binding *TaskTraceTeamBinding, digest string, target *files.File, observed string) error {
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
	if observed != "" {
		return target.RestoreDamaged(source, digest, observed)
	}
	return target.RestoreMissing(source, digest)
}

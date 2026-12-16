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
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"xorm.io/xorm"
)

// The original device ID remains the key for local checkpoints and deterministic
// child node IDs. A copied database may need a separate publication file for
// just one share; do not change the identities of the user's other tasks.
func (binding *TaskTraceTeamBinding) writerDevice(device string) string {
	if binding.WriterDeviceID != "" {
		return binding.WriterDeviceID
	}
	return device
}

func taskTraceValidWriterID(id string) bool {
	if id == "" {
		return true
	}
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id
}

// The caller holds the share lock. An actor file with an unexpected hash is
// evidence of a second writer only when the exact prior publication was also
// committed in this SQLite database. Never infer a fork from a rolled-back
// request, a moved repository, an unrelated node, or legacy metadata alone.
func taskTraceWriterDiverged(binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, actor, device string, journal *taskTraceTeamSyncJournal, stored *TaskTraceTeamSnapshot) bool {
	if journal == nil || journal.PublishedHash == "" || journal.PublishedHash != binding.LastSnapshotHash ||
		binding.PendingRootUID != "" || manifest.ShareID != binding.ShareID || manifest.RootNode == "" ||
		binding.RootTaskID <= 0 || binding.NodeTasks[manifest.RootNode] != binding.RootTaskID {
		return false
	}
	prior := &journal.Before
	if prior.ShareID != binding.ShareID || prior.RootTaskID != binding.RootTaskID ||
		prior.NodeTasks[manifest.RootNode] != binding.RootTaskID || prior.Secret != binding.Secret ||
		prior.WriterDeviceID != binding.WriterDeviceID || !taskTraceTeamMembersEqual(prior.Owner, binding.Owner) ||
		!strings.EqualFold(filepath.Clean(prior.Repository), filepath.Clean(binding.Repository)) {
		return false
	}
	if !taskTraceReconnectIdentity(stored, binding, actor, binding.writerDevice(device)) {
		return false
	}
	if _, exists := taskTraceTeamTaskMap(*stored)[manifest.RootNode]; !exists {
		removed := stored.TaskStates[manifest.RootNode]
		if !removed.Deleted || removed.Version == 0 || removed.EventID == "" {
			return false
		}
	}
	hash := taskTraceTeamSnapshotHash(*stored)
	return hash != "" && hash != binding.LastSnapshotHash
}

func taskTraceTeamWriterBaseline(binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, actor, device string, journal *taskTraceTeamSyncJournal, override []*TaskTraceTeamSnapshot) (*TaskTraceTeamSnapshot, error) {
	writer := binding.writerDevice(device)
	// Explicit reconnection to a different endpoint already preserves the
	// destination in an archive. Its contents never identify a second writer.
	if len(override) > 0 && (journal == nil || !strings.EqualFold(filepath.Clean(journal.Before.Repository), filepath.Clean(binding.Repository))) {
		return override[0], nil
	}
	if binding.LastSnapshotHash == "" && binding.LastSync.IsZero() {
		return nil, nil
	}
	stored, err := taskTraceTeamReadPublishedView(binding, actor, writer)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	// A missing actor file is not evidence of a local edit. Reuse only
	// the exact previous publication backed by the committed journal.
	if stored == nil && len(override) == 0 && journal != nil && journal.PublishedHash != "" &&
		journal.PublishedHash == binding.LastSnapshotHash && journal.Before.Secret == binding.Secret &&
		strings.EqualFold(filepath.Clean(journal.Before.Repository), filepath.Clean(binding.Repository)) &&
		taskTraceReconnectIdentity(journal.Previous, binding, actor, writer) && taskTraceTeamSnapshotHash(*journal.Previous) == journal.PublishedHash {
		return journal.Previous, nil
	}
	if !taskTraceWriterDiverged(binding, manifest, actor, device, journal, stored) {
		if len(override) != 0 {
			return override[0], nil
		}
		return stored, nil
	}

	// Never reconcile unseen rows in the other writer's file as local deletes.
	// Reuse an exact local anchor or just this installation's deletion receipts.
	var previous *TaskTraceTeamSnapshot
	if taskTraceReconnectIdentity(journal.Previous, binding, actor, writer) && taskTraceTeamSnapshotHash(*journal.Previous) == journal.PublishedHash {
		anchor := *journal.Previous
		previous = &anchor
	} else {
		previous = taskTraceReconnectDeleteReceipts(journal, binding, manifest, actor, writer)
	}
	// BeginSync journals this identity before the first write. Recovery reuses
	// it even when the snapshot reached the share before the SQLite commit.
	binding.WriterDeviceID = uuid.NewString()
	if previous != nil {
		previous.DeviceID = binding.WriterDeviceID
	}
	return previous, nil
}

// A stale conflict dialog cannot safely replace an independently updated
// snapshot. Let the regular sync fork the writer before reviewing it again.
func taskTraceCheckWriterBeforeResolve(s *xorm.Session, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, actor, device string, previous *TaskTraceTeamSnapshot) error {
	if previous == nil || binding.LastSnapshotHash == "" || taskTraceTeamSnapshotHash(*previous) == binding.LastSnapshotHash {
		return nil
	}
	journal, err := taskTraceReconnectJournal(s, binding, actor, device)
	if err != nil {
		return err
	}
	if taskTraceWriterDiverged(binding, manifest, actor, device, journal, previous) {
		return errTaskTraceStaleResolution{}
	}
	return nil
}

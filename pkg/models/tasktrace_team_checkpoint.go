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
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"xorm.io/xorm"
)

// TaskTraceTeamSyncCheckpoint commits alongside imported tasks and comments.
// The recovery journal is written first, so a process exit cannot turn an
// uncommitted import into a local deletion on the next synchronization.
type TaskTraceTeamSyncCheckpoint struct {
	ID         string `xorm:"varchar(64) not null pk"`
	Generation string `xorm:"varchar(36) not null"`
}

func (TaskTraceTeamSyncCheckpoint) TableName() string { return "tasktrace_team_sync_checkpoints" }

type taskTraceNewChild struct {
	LocalID int64             `json:"local_id"`
	Task    TaskTraceTeamTask `json:"task"`
}

type taskTraceTeamSyncJournal struct {
	DeliveredNotices map[string]bool                   `json:"delivered_notices,omitempty"`
	Introduced       []taskTraceNewChild               `json:"introduced,omitempty"`
	PublishedHash    string                            `json:"published_hash,omitempty"`
	ReconnectDeleted map[string][]TaskTraceTeamComment `json:"reconnect_deleted,omitempty"`
	ID               string                            `json:"id"`
	Generation       string                            `json:"generation"`
	Before           TaskTraceTeamBinding              `json:"before"`
	Previous         *TaskTraceTeamSnapshot            `json:"previous,omitempty"`
}

func taskTraceTeamCheckpointID(shareID, actor, device string) string {
	digest := sha256.Sum256([]byte(shareID + "\x00" + device + "\x00" + strings.ToLower(actor)))
	return hex.EncodeToString(digest[:])
}

func taskTraceTeamJournalPath(id string) string {
	return filepath.Join(filepath.Dir(taskTraceTeamStatePath()), "team-sync-recovery", id+".json")
}

// Record only the first local version of newly published children. If the
// shared write succeeds but our transaction rolls back, another member can
// edit those children before we retry. Their edits must be compared with
// what we sent, never with an empty or already edited shared baseline.
func taskTraceJournalNewChildren(checkpoint *TaskTraceTeamSyncCheckpoint, binding *TaskTraceTeamBinding, local TaskTraceTeamSnapshot) error {
	var added []taskTraceNewChild
	for _, task := range local.Tasks {
		if _, exists := local.Base[task.NodeID]; !exists && binding.NodeTasks[task.NodeID] != 0 {
			added = append(added, taskTraceNewChild{LocalID: binding.NodeTasks[task.NodeID], Task: task})
		}
	}
	if len(added) == 0 {
		return nil
	}
	path := taskTraceTeamJournalPath(checkpoint.ID)
	var journal taskTraceTeamSyncJournal
	if err := taskTraceTeamReadJSON(path, &journal); err != nil {
		return err
	}
	for _, child := range added {
		if journal.Before.NodeTasks[child.Task.NodeID] == 0 {
			journal.Introduced = append(journal.Introduced, child)
		}
	}
	if len(journal.Introduced) == 0 {
		return nil
	}
	return taskTraceTeamWriteJSON(path, &journal)
}

func (j *taskTraceTeamSyncJournal) recoverChildren(s *xorm.Session, manifest *TaskTraceTeamManifest, actor, device string, pruned map[string]bool) error {
	// Adding verified children changes the hash of the recovery baseline.
	// Never promote a missing or mismatched publication to a trusted one.
	trusted := len(j.Introduced) != 0 && j.Previous != nil && j.Before.LastSnapshotHash != "" &&
		taskTraceTeamSnapshotHash(*j.Previous) == j.Before.LastSnapshotHash
	for _, child := range j.Introduced {
		node := child.Task.NodeID
		if _, shared := manifest.Base[node]; !shared || pruned[node] {
			continue
		}
		var local Task
		found, err := s.Unscoped().ID(child.LocalID).Get(&local)
		if err != nil {
			return err
		}
		// A new row may have reused a rolled-back ID. Never associate it
		// with a shared node unless its original immutable identity matches.
		if !found || taskTraceNewSharedNode(j.Before.ShareID, actor, device, local) != node {
			continue
		}
		if j.Before.NodeTasks == nil {
			j.Before.NodeTasks = map[string]int64{}
		}
		if j.Before.Base == nil {
			j.Before.Base = map[string]TaskTraceTeamBase{}
		}
		j.Before.NodeTasks[node] = local.ID
		j.Before.Base[node] = taskTraceTeamBaseFromSnapshot(TaskTraceTeamSnapshot{Tasks: []TaskTraceTeamTask{child.Task}})[node]
		if j.Previous != nil {
			j.Previous.Tasks = append(j.Previous.Tasks, child.Task)
		}
	}
	if trusted {
		j.Before.LastSnapshotHash = taskTraceTeamSnapshotHash(*j.Previous)
	}
	return nil
}

func taskTraceTeamBeginSync(s *xorm.Session, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, actor, device string, pruned map[string]bool, resolving bool, previousOverride ...*TaskTraceTeamSnapshot) (*TaskTraceTeamSyncCheckpoint, *TaskTraceTeamSnapshot, bool, error) {
	if !s.IsInTx() {
		return nil, nil, false, errors.New("team synchronization requires a database transaction")
	}
	id := taskTraceTeamCheckpointID(binding.ShareID, actor, device)
	path := taskTraceTeamJournalPath(id)
	var previous *TaskTraceTeamSnapshot
	recovered := false
	var journal taskTraceTeamSyncJournal
	var committedJournal *taskTraceTeamSyncJournal
	// A fresh import allocated the entire tree in this transaction. Any
	// earlier attempt's numeric IDs were rolled back and must not be replayed.
	if binding.PendingRootUID == "" {
		if err := taskTraceTeamReadJSON(path, &journal); err == nil {
			if journal.ID != id || journal.Generation == "" || journal.Before.ShareID != binding.ShareID ||
				journal.Before.RootTaskID != binding.RootTaskID || !taskTraceValidWriterID(journal.Before.WriterDeviceID) {
				return nil, nil, false, errors.New("team synchronization recovery journal does not match the local task")
			}
			var committed TaskTraceTeamSyncCheckpoint
			found, err := s.ID(id).Get(&committed)
			if err != nil {
				return nil, nil, false, err
			}
			if !found || committed.Generation != journal.Generation {
				// Only a full sync can safely recover an interrupted publication.
				if resolving {
					return nil, nil, false, errTaskTraceStaleResolution{}
				}
				// Keep personal preferences and a relocated repository path. Only the
				// synchronization metadata must return to the pre-transaction state.
				if err := journal.recoverChildren(s, manifest, actor, device, pruned); err != nil {
					return nil, nil, false, err
				}
				before := journal.Before
				before.Repository, before.Secret, before.Notify = binding.Repository, binding.Secret, binding.Notify
				before.OutstandingPriorities = binding.OutstandingPriorities
				before.restoreImportedNotices(binding)
				*binding = before
				previous = journal.Previous
				recovered = true
			} else {
				journal.verifyLegacyPublication(binding)
				committedJournal = &journal
			}
		} else if !os.IsNotExist(err) {
			return nil, nil, false, err
		}
	}
	if !recovered {
		var err error
		writer := binding.WriterDeviceID
		previous, err = taskTraceTeamWriterBaseline(binding, manifest, actor, device, committedJournal, previousOverride)
		if err != nil {
			return nil, nil, false, err
		}
		// A dialog from a copied installation has not reviewed the other writer's edits.
		if resolving && binding.WriterDeviceID != writer {
			return nil, nil, false, errTaskTraceStaleResolution{}
		}
	}
	checkpoint := &TaskTraceTeamSyncCheckpoint{ID: id, Generation: uuid.NewString()}
	// Outbox writes are independent of the SQLite transaction. Keep only
	// an interrupted generation's receipts until its retry has committed.
	var delivered map[string]bool
	if recovered {
		delivered = journal.DeliveredNotices
	}
	journal = taskTraceTeamSyncJournal{ID: id, Generation: checkpoint.Generation, Before: *binding, Previous: previous, DeliveredNotices: delivered}
	journal.Before.PendingRootUID = ""
	taskTraceDropPrunedCheckpointRows(pruned, &journal)
	if err := taskTraceTeamWriteJSON(path, &journal); err != nil {
		return nil, nil, false, err
	}
	return checkpoint, previous, recovered, nil
}

func taskTraceTeamCheckpointGeneration(binding *TaskTraceTeamBinding) (string, error) {
	stable := *binding
	stable.PendingRootUID = ""
	stable.LastSync = time.Time{}
	content, err := json.Marshal(stable)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(content)
	return hex.EncodeToString(digest[:16]), nil
}

// Older journals recorded the digest of the entire post-sync binding in
// SQLite, including LastSnapshotHash. Only upgrade an in-memory receipt after
// matching the committed SQLite generation and reconstructing that digest.
func (j *taskTraceTeamSyncJournal) verifyLegacyPublication(binding *TaskTraceTeamBinding) {
	if j.PublishedHash != "" || binding.LastSnapshotHash == "" || j.Generation == "" {
		return
	}
	if generation, err := taskTraceTeamCheckpointGeneration(binding); err == nil && generation == j.Generation {
		j.PublishedHash = binding.LastSnapshotHash
	}
}

func taskTraceTeamFinishSync(s *xorm.Session, checkpoint *TaskTraceTeamSyncCheckpoint, binding *TaskTraceTeamBinding, final TaskTraceTeamSnapshot, excluded map[string]bool, journal *taskTraceTeamSyncJournal) error {
	binding.rememberDuplicateAttachments(final)
	generation, err := taskTraceTeamCheckpointGeneration(binding)
	if err != nil {
		return err
	}
	checkpoint.Generation = generation
	path := taskTraceTeamJournalPath(checkpoint.ID)
	journal.Generation = checkpoint.Generation
	journal.PublishedHash = binding.LastSnapshotHash
	journal.ReconnectDeleted = taskTraceReconnectDeleted(final, excluded)
	for node := range journal.ReconnectDeleted {
		if _, ok := binding.Base[node]; !ok {
			delete(journal.ReconnectDeleted, node)
		}
	}
	if err := taskTraceTeamWriteJSON(path, journal); err != nil {
		return err
	}
	var committed TaskTraceTeamSyncCheckpoint
	found, err := s.ID(checkpoint.ID).Get(&committed)
	if err != nil {
		return err
	}
	if found && committed.Generation == checkpoint.Generation {
		// Idle polling must not write to SQLite or trigger database-change UI refreshes.
		return nil
	}
	// The enclosing transaction/savepoint makes replacement atomic even when
	// the process is killed before its final Commit.
	if _, err := s.ID(checkpoint.ID).Delete(&TaskTraceTeamSyncCheckpoint{}); err != nil {
		return err
	}
	_, err = s.Insert(checkpoint)
	return err
}

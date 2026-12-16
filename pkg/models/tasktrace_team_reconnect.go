// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"code.vikunja.io/api/pkg/web"
	"xorm.io/xorm"
)

// The caller holds the destination share lock and validated its current manifest.
// Reimporting the same authenticated share repairs its endpoint, rather than
// making duplicate local tasks or discarding local edits and personal structure.
func taskTraceTeamReconnectBinding(s *xorm.Session, a web.Auth, state *taskTraceTeamState, binding *TaskTraceTeamBinding, repository string, link taskTraceTeamLink, manifest TaskTraceTeamManifest, actor string) (*TaskTraceTeamStatus, error) {
	root, err := GetTaskByIDSimple(s, binding.RootTaskID)
	if err != nil {
		return nil, err
	}
	canWriteProject, err := (&Project{ID: root.ProjectID}).CanWrite(s, a)
	if err != nil {
		return nil, err
	}
	if !canWriteProject {
		return nil, ErrGenericForbidden{}
	}
	if binding.Secret != link.Secret || !taskTraceTeamMembersEqual(binding.Owner, manifest.Owner) || binding.NodeTasks[manifest.RootNode] != binding.RootTaskID {
		return nil, errors.New("the new link does not match the existing collaboration identity or shared root")
	}
	originalRepository := binding.Repository
	moving := !strings.EqualFold(filepath.Clean(originalRepository), filepath.Clean(repository))
	journal, err := taskTraceReconnectJournal(s, binding, actor, state.DeviceID)
	if err != nil {
		return nil, err
	}
	writer := binding.writerDevice(state.DeviceID)
	var published *TaskTraceTeamSnapshot
	if moving {
		target := *binding
		target.Repository = repository
		published, err = taskTraceTeamReadPublishedView(&target, actor, writer)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	previous, err := taskTraceReconnectPrevious(journal, binding, &manifest, actor, writer, published, moving)
	if err != nil {
		return nil, err
	}
	binding.Repository = repository
	binding.Members = manifest.Members
	if moving {
		binding.Base, err = taskTraceTeamReconnectionBase(binding, &manifest, originalRepository, actor, writer, published, journal != nil)
		if err != nil {
			return nil, err
		}
	}
	ids := make([]int64, 0, len(binding.NodeTasks))
	for _, id := range binding.NodeTasks {
		ids = append(ids, id)
	}
	plan, err := taskTracePlanLocalView(s, state, binding, actor, ids, 0)
	if err != nil {
		return nil, err
	}
	restored, err := plan.hydrate(s, a, binding, actor, writer)
	if err != nil {
		return nil, err
	}
	if restored != nil {
		// Only these pruned rows were rebuilt from the destination. Keep
		// the original fork comparison for all remaining local edits.
		if previous == nil {
			previous = &TaskTraceTeamSnapshot{}
		}
		previous = taskTraceKeepRemoteViewRows(plan.pruned.prunedNodes(), previous, restored)
	}
	if err := plan.show(s, a); err != nil {
		return nil, err
	}
	if err := taskTraceTeamMergeBinding(s, a, state, binding, actor, previous); err != nil {
		return nil, err
	}
	if err := taskTraceTeamSaveState(*state); err != nil {
		return nil, err
	}
	status, err := taskTraceTeamStatusLockedFast(s, a, *state)
	return &status, err
}

func taskTraceTeamReconnectionBase(binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, originalRepository, actor, device string, published *TaskTraceTeamSnapshot, committed bool) (map[string]TaskTraceTeamBase, error) {
	// Preserve the destination's pre-reconnection snapshot before the normal
	// writer replaces its file. The deterministic archive also preserves
	// the common baseline if a reconnect is interrupted and retried.
	archiveID := fmt.Sprintf("reconnect-%x", sha256.Sum256([]byte(originalRepository+"\x00"+actor+"\x00"+device)))
	archivePath := taskTraceTeamSnapshotPath(binding, actor, archiveID)
	var destinationSnapshot TaskTraceTeamSnapshot
	err := taskTraceTeamReadJSON(archivePath, &destinationSnapshot)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err == nil && !taskTraceReconnectIdentity(&destinationSnapshot, binding, actor, archiveID) {
		return nil, errors.New("the saved reconnection baseline does not match this installation")
	}
	// Reuse the archive on an interrupted attempt. After a committed visit
	// the real device file has advanced; keeping the very first archive would
	// turn edits already accepted there into fresh conflicts on every return.
	if os.IsNotExist(err) || (committed && published != nil) {
		if published != nil {
			destinationSnapshot = *published
		} else {
			destinationSnapshot = TaskTraceTeamSnapshot{Schema: taskTraceTeamSchema, ShareID: binding.ShareID, Actor: actor}
		}
		destinationSnapshot.DeviceID = archiveID
		if err := taskTraceTeamWriteSnapshot(binding, destinationSnapshot); err != nil {
			return nil, err
		}
	}
	// An edit acknowledged by the old endpoint was not acknowledged by the
	// destination. Use their last common values, not the old endpoint's
	// latest values, or previously saved local edits would look unchanged.
	destinationBase := taskTraceTeamBaseFromSnapshot(destinationSnapshot)
	for node := range binding.NodeTasks {
		if _, found := destinationBase[node]; !found {
			destinationBase[node] = taskTraceReconnectMissingBase(binding, manifest, actor, device, node)
		}
	}
	return destinationBase, nil
}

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
	"net/http"
	"slices"
	"sort"
	"strings"

	"code.vikunja.io/api/pkg/web"
)

type errTaskTraceStaleResolution struct{}

func (errTaskTraceStaleResolution) Error() string {
	return "collaboration conflict changed, sync before resolving"
}

//nolint:gosmopolitan // Shown directly by TaskTrace clients.
func (errTaskTraceStaleResolution) HTTPError() web.HTTPError {
	return web.HTTPError{HTTPCode: http.StatusConflict, Code: 4099, Message: "协作内容已变化或冲突已被处理，请同步后重新核对。"}
}

// A status request reads the local view only. A third writer may have added or
// withdrawn an option while the dialog was open, without changing manifest.Base.
// Check the reviewed field values again under the same share lock as the write.
// Unrelated fields, new comments and attachment preview URLs must not block it.
func taskTraceCheckReviewedVersions(binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, reviewed []TaskTraceTeamConflict, planned []taskTraceTeamResolutionRecord, local TaskTraceTeamSnapshot, snapshots []TaskTraceTeamSnapshot, previous map[string]taskTraceTeamResolutionRecord) error {
	states := taskTraceTeamTaskStatesFromSnapshots(binding, manifest, snapshots)
	for i := range snapshots {
		if snapshots[i].DeviceID == local.DeviceID && strings.EqualFold(snapshots[i].Actor, local.Actor) {
			snapshots[i] = local
			break
		}
	}
	current := taskTraceTeamAcknowledgeSnapshots(snapshots, manifest)
	current = taskTraceTeamFilterSnapshotsPermissions(current, binding, manifest)
	taskTraceRebaseReviewedMoves(manifest, previous, current)
	for i := range current {
		taskTraceProjectItemRoutes(&current[i], manifest)
	}
	for i := range planned {
		record := &planned[i]
		if states[record.NodeID].Deleted {
			return errTaskTraceStaleResolution{}
		}
		if len(record.Compared) == 0 {
			continue // Older clients recorded no version set.
		}
		field := record.Field
		key := record.NodeID + ":" + field
		base := taskTraceTeamBaseValue(manifest.Base[record.NodeID], field)
		versions := taskTraceTeamComparedVersions(current, record.NodeID, field, base, binding.ResolutionAcks[key])
		// Equal sets of values do not imply the same contributors or the
		// same independently merged text. Check the actual review as well.
		sameVersions := slices.Equal(versions, record.Compared)
		if !sameVersions || field == "description" || strings.HasPrefix(field, "outstanding:") {
			if !record.refreshReviewedDecision(binding, manifest, reviewed, current, local, base, binding.ResolutionAcks[key], sameVersions) {
				return errTaskTraceStaleResolution{}
			}
			record.Compared = versions
		}
		if record.unseenEdit(local) {
			return errTaskTraceStaleResolution{}
		}
		record.rememberReviewedDevices(previous[key], previous[key].reviewSources(current, snapshots))
		if base == "" && record.Value != "" && strings.HasPrefix(field, "outstanding:") {
			record.rememberRemovedOrigin(current, binding.ResolutionAcks[key])
		}
		record.rememberRoutedSources(manifest, snapshots, current)
	}
	return nil
}

func (binding *TaskTraceTeamBinding) pendingResolutionKeys(manifest *TaskTraceTeamManifest, records map[string]taskTraceTeamResolutionRecord, actor string, pruned map[string]bool) []string {
	keys := make([]string, 0, len(records))
	for key, record := range records {
		if record.ID == "" || binding.ResolutionAcks[key] == record.ID || pruned[record.NodeID] ||
			key != record.NodeID+":"+record.Field || !taskTraceTeamCan(manifest, record.NodeID, "", actor, false) {
			continue
		}
		if item, ok := strings.CutPrefix(record.Field, "outstanding:"); !ok || item == "" || taskTraceTeamCan(manifest, record.NodeID, item, actor, false) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

// A successful revalidation may carry a new independent edit. Remember
// exactly which earlier dialog it superseded, without treating any of its
// older values as a current publication or acknowledging its import.
func (conflict TaskTraceTeamConflict) reviewReceipt(versions []string) string {
	if conflict.ID == "" || len(versions) == 0 {
		return ""
	}
	return taskTraceTeamVersion(conflict.ID + "\x00" + strings.Join(versions, "\x00"))
}

// Another reviewer can finish one row while we resolve another. Drop only
// that reviewed version, without acknowledging a decision before the normal
// sync has imported it. A local edit must keep its original point of comparison
// before this request replaces the previous publication.
func (binding *TaskTraceTeamBinding) retireResolvedConflicts(records map[string]taskTraceTeamResolutionRecord, previous *TaskTraceTeamSnapshot, local TaskTraceTeamSnapshot, live []TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest) {
	keys := binding.pendingResolutionKeys(manifest, records, local.Actor, nil)
	if len(keys) == 0 {
		return
	}
	if previous != nil && (previous.DeviceID != local.DeviceID || !strings.EqualFold(previous.Actor, local.Actor) ||
		previous.ShareID != binding.ShareID || binding.LastSnapshotHash == "" || taskTraceTeamSnapshotHash(*previous) != binding.LastSnapshotHash) {
		previous = nil
	}
	// A previous partial resolution may already have removed the row from
	// the dialog. It still hasn't been imported. Publishing another choice
	// replaces the whole device snapshot, including edits to that hidden row.
	pending := make(map[string]bool, len(keys))
	for _, key := range keys {
		pending[key] = records[key].pendingContentEdit(binding, previous, local, manifest.AcceptedFields)
	}
	binding.Conflicts = slices.DeleteFunc(binding.Conflicts, func(conflict TaskTraceTeamConflict) bool {
		key := conflict.NodeID + ":" + conflict.Field
		if edited, waiting := pending[key]; !waiting || edited {
			return false
		}
		record := records[key]
		if record.unseenEdit(local) || len(record.Compared) == 0 {
			return false
		}
		versions := binding.ConflictVersions[conflict.ID]
		if !slices.Equal(record.Compared, versions) && (record.PriorReview == "" || record.PriorReview != conflict.reviewReceipt(versions)) {
			return false
		}
		for _, snapshot := range live {
			if record.unseenEdit(snapshot) {
				return false
			}
		}
		delete(binding.ConflictVersions, conflict.ID)
		return true
	})
}

// An older sender may still be editing the pre-move list. Once the user
// resolves that edit at its destination, the old sender must also retire
// the exact transition that was reviewed, even if its option lost. Never
// acknowledge a later edit, a different device, or a field merely mirrored
// in the working copy. Raw and projected snapshots retain the same order.
func (record *taskTraceTeamResolutionRecord) rememberRoutedSources(manifest *TaskTraceTeamManifest, raw, projected []TaskTraceTeamSnapshot) {
	for _, route := range manifest.ItemRoutes {
		if route.To != record.NodeID || route.field() != record.Field {
			continue
		}
		for i, snapshot := range raw {
			before := taskTraceTeamBaseValue(snapshot.Base[route.From], record.Field)
			if before == "" || !taskTraceTeamCan(manifest, route.From, route.Item, snapshot.Actor, true) ||
				!taskTraceTeamCan(manifest, route.To, route.Item, snapshot.Actor, true) {
				continue
			}
			source := taskTraceTeamTaskMap(snapshot)[route.From]
			value := taskTraceTeamCanonicalFieldValue(source, record.Field, taskTraceTeamFieldValue(source, record.Field))
			if value == "" || value == taskTraceTeamCanonicalFieldValue(source, record.Field, before) {
				continue
			}
			target := taskTraceTeamTaskMap(projected[i])[route.To]
			if value != taskTraceTeamCanonicalFieldValue(target, record.Field, taskTraceTeamFieldValue(target, record.Field)) ||
				!record.reviewed(projected[i], target, value) || !slices.Contains(record.Compared, taskTraceTeamVersion(value)) {
				continue
			}
			key, fingerprint := taskTraceTeamFieldReceipt(snapshot, source, record.Field)
			if record.reviewedSources == nil {
				record.reviewedSources = map[string]string{}
			}
			record.reviewedSources[key] = fingerprint
		}
	}
}

// Bind a reviewed change to its author, device, before/after values and the
// previous decision that the device had already read. The same text entered
// by another member or deliberately re-entered later is a distinct edit.
func (record taskTraceTeamResolutionRecord) deviceReceipt(snapshot TaskTraceTeamSnapshot, task TaskTraceTeamTask) (key, fingerprint string) {
	key, fingerprint = taskTraceTeamFieldReceipt(snapshot, task, record.Field)
	ack := snapshot.ResolutionAcks[record.NodeID+":"+record.Field]
	return key, taskTraceTeamVersion(ack + "\x00" + fingerprint)
}

func (record taskTraceTeamResolutionRecord) reviewed(snapshot TaskTraceTeamSnapshot, task TaskTraceTeamTask, value string) bool {
	if record.ReviewedDevices == nil {
		// Older decisions only recorded the set of compared values.
		return slices.Contains(record.Compared, taskTraceTeamVersion(value))
	}
	key, fingerprint := record.deviceReceipt(snapshot, task)
	return record.ReviewedDevices[key] == fingerprint
}

// A writer still awaiting a previous decision cannot contribute a new
// choice. Compare its exact publication to the earlier receipt. Acknowledging
// a selected edit can replace its original baseline with the winning value,
// masking a later offline undo. Keep the filtered view for new decisions.
func (record taskTraceTeamResolutionRecord) reviewSources(current, published []TaskTraceTeamSnapshot) []TaskTraceTeamSnapshot {
	if record.ID == "" {
		return current
	}
	key := record.NodeID + ":" + record.Field
	sources := slices.Clone(current)
	for i, snapshot := range current {
		if snapshot.ResolutionAcks[key] != record.ID && i < len(published) &&
			snapshot.DeviceID == published[i].DeviceID && snapshot.Actor == published[i].Actor {
			sources[i] = published[i]
		}
	}
	return sources
}

// Only the newest decision per field is stored. Keep at most one receipt per
// published device, including a device still waiting for an earlier decision.
// Never add a stale device's value to the new dialog's set of reviewed choices.
func (record *taskTraceTeamResolutionRecord) rememberReviewedDevices(previous taskTraceTeamResolutionRecord, snapshots []TaskTraceTeamSnapshot) {
	record.ReviewedDevices = map[string]string{}
	fieldKey := record.NodeID + ":" + record.Field
	for _, snapshot := range snapshots {
		task, ok := taskTraceTeamTaskMap(snapshot)[record.NodeID]
		if !ok {
			continue
		}
		key, fingerprint := record.deviceReceipt(snapshot, task)
		if previous.ID != "" && snapshot.ResolutionAcks[fieldKey] != previous.ID {
			if previous.ReviewedDevices[key] == fingerprint {
				record.ReviewedDevices[key] = fingerprint
			}
			continue
		}
		value := taskTraceTeamCanonicalFieldValue(task, record.Field, taskTraceTeamFieldValue(task, record.Field))
		if slices.Contains(record.Compared, taskTraceTeamVersion(value)) {
			record.ReviewedDevices[key] = fingerprint
		}
	}
}

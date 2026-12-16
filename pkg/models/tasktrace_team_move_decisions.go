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
	"strings"

	"xorm.io/xorm"
)

// The decision is durable before the next merge updates manifest.Base. If
// that merge also moves the item, shift the chosen value, not the disputed
// one. The normal per-node pass sees the receipt and cannot recreate it.
func (r taskTraceItemRoute) acceptDecision(manifest *TaskTraceTeamManifest, local *TaskTraceTeamSnapshot, decisions map[string]taskTraceTeamResolutionRecord, observed []TaskTraceTeamSnapshot) bool {
	key := r.From + ":" + r.field()
	record, ok := decisions[key]
	if !ok || record.ID == "" || record.NodeID != r.From || record.Field != r.field() || local.ResolutionAcks[key] != record.ID {
		return false
	}
	base, ok := manifest.Base[r.From]
	if !ok || !taskTraceTeamAcceptResolution(manifest, &base, key, record, observed) {
		return false
	}
	manifest.Base[r.From] = base
	return true
}

// Filtering on the destination's decision ID would miss a decision made at
// the old location. Retire exactly the source transitions the reviewer saw
// before projecting them. A subsequent edit, even by the same writer, must
// still participate in the ordinary three-way merge.
func taskTraceRebaseReviewedMoves(manifest *TaskTraceTeamManifest, decisions map[string]taskTraceTeamResolutionRecord, snapshots []TaskTraceTeamSnapshot) {
	for _, route := range manifest.ItemRoutes {
		key := route.From + ":" + route.field()
		record, ok := decisions[key]
		if !ok || record.ID == "" || record.NodeID != route.From || record.Field != route.field() || manifest.AcceptedFields["resolution:"+key] != record.ID {
			continue
		}
		for i := range snapshots {
			snapshot := &snapshots[i]
			if snapshot.ResolutionAcks[key] == record.ID {
				continue
			}
			base, exists := snapshot.Base[route.From]
			if !exists || taskTraceTeamBaseValue(base, record.Field) == "" {
				continue
			}
			task := taskTraceTeamTaskMap(*snapshot)[route.From]
			value := taskTraceTeamCanonicalFieldValue(task, record.Field, taskTraceTeamFieldValue(task, record.Field))
			if value != "" && record.reviewed(*snapshot, task, value) {
				taskTraceTeamSetBaseValue(&base, record.Field, value)
				snapshot.Base[route.From] = base
			}
		}
	}
}

// When two members move the same row to different lists, a decision can
// refer to a location that this device never saw. Creating the chosen row
// there gives the next drag a second (and incorrect) editing baseline.
// Only skip replay for an already committed decision at a retired address
// with no local value or baseline. A real pending edit or delete at that
// address must still take the ordinary resolution path.
func (record taskTraceTeamResolutionRecord) retiredItem(manifest *TaskTraceTeamManifest, local TaskTraceTeamSnapshot) bool {
	item, ok := strings.CutPrefix(record.Field, "outstanding:")
	if !ok || item == "" || record.ID == "" || manifest.AcceptedFields["resolution:"+record.NodeID+":"+record.Field] != record.ID {
		return false
	}
	route, ok := manifest.ItemRoutes[taskTraceTeamPermissionKey(record.NodeID, item)]
	if !ok || route.From != record.NodeID || route.Item != item || route.To == route.From || route.To == "" {
		return false
	}
	return taskTraceTeamBaseValue(local.Base[route.From], record.Field) == "" &&
		taskTraceTeamBaseValue(local.Base[route.To], record.Field) != "" &&
		taskTraceTeamFieldValue(taskTraceTeamTaskMap(local)[route.From], record.Field) == ""
}

// Missing from the source can mean a delete or a queued drag. Only rebase
// the latter onto the exact losing version published by this installation.
// Keep genuine deletion checkpoints anchored to their original baseline.
func (record taskTraceTeamResolutionRecord) rebasePendingMove(s *xorm.Session, binding *TaskTraceTeamBinding, previous *TaskTraceTeamSnapshot, current TaskTraceTeamSnapshot) error {
	item, ok := strings.CutPrefix(record.Field, "outstanding:")
	if !ok || previous == nil || len(record.Compared) == 0 || taskTraceTeamFieldValue(taskTraceTeamTaskMap(current)[record.NodeID], record.Field) != "" {
		return nil
	}
	var row TaskTraceTeamSyncCheckpoint
	found, err := s.ID(taskTraceMoveKey(binding.ShareID, item)).Get(&row)
	if err != nil || !found {
		return err
	}
	from, to, err := taskTraceMoveEnds(row)
	if err != nil || from == to || from != binding.NodeTasks[record.NodeID] {
		return err
	}
	target := taskTraceTeamNodeForTask(binding, to)
	if target == "" || taskTraceTeamFieldValue(taskTraceTeamTaskMap(current)[target], record.Field) == "" {
		return nil
	}
	old := taskTraceTeamTaskMap(*previous)[record.NodeID]
	prior := taskTraceTeamCanonicalFieldValue(old, record.Field, taskTraceTeamFieldValue(old, record.Field))
	base := binding.Base[record.NodeID]
	taskTraceTeamSetBaseValue(&base, record.Field, prior)
	binding.Base[record.NodeID] = base
	return nil
}

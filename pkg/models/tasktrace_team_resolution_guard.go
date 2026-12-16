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
func taskTraceCheckReviewedVersions(binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, planned []taskTraceTeamResolutionRecord, local TaskTraceTeamSnapshot, snapshots []TaskTraceTeamSnapshot) error {
	states := taskTraceTeamTaskStatesFromSnapshots(binding, manifest, snapshots)
	for i := range snapshots {
		if snapshots[i].DeviceID == local.DeviceID && strings.EqualFold(snapshots[i].Actor, local.Actor) {
			snapshots[i] = local
			break
		}
	}
	current := taskTraceTeamAcknowledgeSnapshots(snapshots, manifest)
	current = taskTraceTeamFilterSnapshotsPermissions(current, binding, manifest)
	for _, record := range planned {
		if states[record.NodeID].Deleted || record.unseenEdit(local) {
			return errTaskTraceStaleResolution{}
		}
		if len(record.Compared) == 0 {
			continue // Older clients recorded no version set.
		}
		field := record.Field
		key := record.NodeID + ":" + field
		base := taskTraceTeamBaseValue(manifest.Base[record.NodeID], field)
		versions := taskTraceTeamComparedVersions(current, record.NodeID, field, base, binding.ResolutionAcks[key])
		if !slices.Equal(versions, record.Compared) {
			return errTaskTraceStaleResolution{}
		}
	}
	return nil
}

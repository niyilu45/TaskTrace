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
	"errors"
)

// Older clients re-encode manifest.json without the newer location and
// comment receipt fields. Their accepted_fields map survives this round-trip.
// Keep a compact copy keyed to the same share, in the same atomic write.
// It contains IDs and digests only, never note text, comment bodies or files.
type taskTraceCompatReceipts struct {
	Routes   map[string]taskTraceItemRoute `json:"routes,omitempty"`
	Comments map[string]string             `json:"comments,omitempty"`
}

func taskTraceCompatKey(manifest *TaskTraceTeamManifest) string {
	return "sync-receipts:" + taskTraceTeamVersion(manifest.ShareID+"\x00"+manifest.TokenHash)
}

func taskTraceSaveCompatReceipts(manifest *TaskTraceTeamManifest) error {
	if len(manifest.ItemRoutes) == 0 && len(manifest.AcceptedComments) == 0 {
		if len(manifest.AcceptedFields) > 0 {
			delete(manifest.AcceptedFields, taskTraceCompatKey(manifest))
		}
		return nil
	}
	data, err := json.Marshal(taskTraceCompatReceipts{Routes: manifest.ItemRoutes, Comments: manifest.AcceptedComments})
	if err != nil {
		return err
	}
	if manifest.AcceptedFields == nil {
		manifest.AcceptedFields = map[string]string{}
	}
	manifest.AcceptedFields[taskTraceCompatKey(manifest)] = string(data)
	return nil
}

func taskTraceRestoreCompatReceipts(manifest *TaskTraceTeamManifest) error {
	if len(manifest.AcceptedFields) == 0 || (len(manifest.ItemRoutes) != 0 && len(manifest.AcceptedComments) != 0) {
		return nil
	}
	encoded := manifest.AcceptedFields[taskTraceCompatKey(manifest)]
	if encoded == "" {
		return nil
	}
	var saved taskTraceCompatReceipts
	if err := json.Unmarshal([]byte(encoded), &saved); err != nil {
		return err
	}
	if len(manifest.ItemRoutes) == 0 {
		for key, r := range saved.Routes {
			if r.From == "" || r.To == "" || r.From == r.To || r.Item == "" ||
				taskTraceTeamPermissionKey(r.From, r.Item) != key {
				return errors.New("invalid shared item location")
			}
		}
		manifest.ItemRoutes = saved.Routes
	}
	if len(manifest.AcceptedComments) == 0 {
		manifest.AcceptedComments = saved.Comments
	}
	return nil
}

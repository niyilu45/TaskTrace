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
	"testing"

	"code.vikunja.io/api/pkg/files"
	"github.com/stretchr/testify/require"
)

func TestTaskTraceTeamMoveIndependentPhoto(t *testing.T) {
	const (
		scope = "child/outstanding/entry"
		image = `<img src="/api/v1/tasks/9/attachments/13">`
		list  = `<ul><li data-id="entry">` + image + `</li></ul>`
	)
	photo := TaskTraceTeamAttachment{ID: "digest", Name: "visible.png", Mime: "image/png", Size: 144, SourceTaskID: 9, SourceAttachmentID: 13}
	for _, scenario := range []string{
		"published", "wrong-device", "wrong-root", "wrong-task", "wrong-hash", "unpublished", "renamed",
		"alias", "new-id", "other-item", "old-activity", "shared-base", "old-copy", "new-copy",
	} {
		t.Run(scenario, func(t *testing.T) {
			manifest := TaskTraceTeamManifest{ShareID: "s", RootNode: "root", Base: map[string]TaskTraceTeamBase{"child": {}}}
			binding := TaskTraceTeamBinding{ShareID: "s", RootTaskID: 4, NodeTasks: map[string]int64{"root": 4, "child": 9}}
			prior := TaskTraceTeamSnapshot{Schema: taskTraceTeamSchema, ShareID: "s", DeviceID: "device", Actor: "bob",
				Tasks: []TaskTraceTeamTask{{NodeID: "child", Attachments: []TaskTraceTeamAttachment{photo}}}}
			local := prior
			current := photo
			current.localSource = &files.File{}
			moves := []taskTraceItemTransfer{{from: "root", to: "child", id: "entry"}}
			old := &prior.Tasks[0]
			switch scenario {
			case "wrong-device":
				prior.DeviceID = "other"
			case "wrong-root":
				binding.RootTaskID++
			case "wrong-task":
				binding.NodeTasks["child"]++
			case "unpublished":
				old.Attachments = nil
			case "renamed":
				current.Name = "private.png"
			case "alias":
				current.localSource = nil
			case "new-id":
				old.Attachments[0].SourceAttachmentID++
			case "other-item":
				old.Outstanding = `<ul><li data-id="other">` + image + `</li></ul>`
			case "old-activity":
				old.Comments = []TaskTraceTeamComment{{Body: image}}
			case "shared-base":
				manifest.Base["child"] = TaskTraceTeamBase{Outstanding: `<img src="tasktrace-team-attachment:digest">`}
			case "old-copy":
				manifest.AcceptedFields = map[string]string{"move-photo:digest:another": "child/outstanding/other"}
			case "new-copy":
				moves[0].copies = map[string]string{"move-photo:digest:another": scope}
			}
			binding.LastSnapshotHash = taskTraceTeamSnapshotHash(prior)
			if scenario == "wrong-hash" {
				prior.Tasks[0].Title = "uncommitted"
			}
			local.Tasks = []TaskTraceTeamTask{{NodeID: "child", Outstanding: list, Attachments: []TaskTraceTeamAttachment{current}}}
			taskTracePlanIndependentMoveFiles(moves, &binding, &manifest, local, &prior)
			key := taskTraceReusedImageKey(manifest.ShareID, scope, photo)
			if scenario == "published" {
				require.Equal(t, scope, moves[0].copies[key])
			} else {
				require.NotContains(t, moves[0].copies, key)
			}
		})
	}
}

func TestTaskTraceTeamMoveIndependentPhotoRecipient(t *testing.T) {
	const (
		scope = "child/outstanding/entry"
		img   = `<img src="tasktrace-team-attachment:digest">`
	)
	file := TaskTraceTeamAttachment{ID: "digest", Name: "visible.png", Mime: "image/png", Size: 144}
	private := file
	private.Name = "private.png"
	manifest := TaskTraceTeamManifest{
		ShareID: "s", Owner: "alice", Members: []string{"alice", "reader"},
		Permissions: map[string][]TaskTraceTeamMemberPermission{
			scope: {{Username: "reader"}}, "child/outstanding/other": {{Username: "reader"}},
		},
		Base:           map[string]TaskTraceTeamBase{"child": {Outstanding: `<ul><li data-id="entry">` + img + `</li></ul>`}},
		AcceptedFields: map[string]string{taskTraceReusedImageKey("s", scope, file): scope},
	}
	task := TaskTraceTeamTask{
		NodeID: "child", Outstanding: manifest.Base["child"].Outstanding,
		Comments:    []TaskTraceTeamComment{{Body: `<p data-tasktrace-comment-type="item-activity" data-item-id="entry">` + img + `</p>`}},
		Attachments: []TaskTraceTeamAttachment{private, file},
	}
	view := func(source TaskTraceTeamTask, allowed bool) {
		t.Helper()
		snapshots := []TaskTraceTeamSnapshot{{Tasks: []TaskTraceTeamTask{source}}}
		hidden := taskTraceTeamFilterPrivateItems(snapshots, &manifest, "reader")
		require.Equal(t, !allowed, hidden["child"]["digest"])
		require.Empty(t, snapshots[0].Tasks[0].Comments)
		if allowed {
			require.Equal(t, []TaskTraceTeamAttachment{file}, snapshots[0].Tasks[0].Attachments)
		} else {
			require.Empty(t, snapshots[0].Tasks[0].Attachments)
		}
	}
	view(task, true)
	other := task
	other.Outstanding = `<ul><li data-id="other">` + img + `</li></ul>`
	view(other, false)
	other.Outstanding = ""
	other.Attachments = []TaskTraceTeamAttachment{private}
	view(other, false)
	manifest.AcceptedFields["move-photo:digest:other"] = "child/outstanding/other"
	view(task, false)
}

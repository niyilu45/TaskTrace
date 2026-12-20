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
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"xorm.io/xorm"
)

// A local row may be published through both a subtask link and its parent
// link. Its source identity is known only to the publishing device. Hash it
// there, without exposing the device identifier or the local database keys.
func taskTraceTeamLocalNoticeID(s *xorm.Session, binding *TaskTraceTeamBinding, device, actor string, change *taskTraceTeamProgressChange) string {
	task, err := GetTaskByIDSimple(s, binding.NodeTasks[change.NodeID])
	if err == nil {
		if id := taskTraceTeamNoticeEventID(device, actor, &task, change); id != "" {
			return id
		}
	}
	return taskTraceTeamProgressNotificationID(binding.ShareID, actor, change)
}

func taskTraceTeamNoticeEventID(device, actor string, task *Task, change *taskTraceTeamProgressChange) string {
	when := change.Comment.Updated
	if when.IsZero() {
		when = change.Comment.Created
	}
	if device == "" || actor == "" || task.ID <= 0 || task.UID == "" || change.Comment.ID == "" || when.IsZero() {
		return ""
	}
	source := strings.Join([]string{
		device, strconv.FormatInt(task.ID, 10), task.UID,
		strings.ToLower(actor), change.Comment.ID,
		// A correction can be timestamped in memory on the first link
		// and read back from SQLite at whole-second precision on the next.
		// Only normalize the event key, never the merge or display time.
		when.UTC().Format(time.RFC3339), taskTraceTeamCommentContent(change.Comment.Body),
	}, "\x00")
	// UUIDv8 with a TaskTrace prefix identifies this event format. Older
	// share-scoped IDs remain distinct, even for identical text and dates.
	id := uuid.NewHash(sha256.New(), uuid.NameSpaceOID, []byte(source), 8)
	id[0], id[1] = 'T', 'T'
	return id.String()
}

func taskTraceTeamEventNotice(id string) bool {
	key, err := uuid.Parse(id)
	return err == nil && key.Version() == 8 && key[0] == 'T' && key[1] == 'T'
}

func taskTraceTeamResolvedNotice(n *TaskTraceTeamNotification) bool {
	return n.TaskID > 0 && (n.SharedCommentID == "" || n.CommentID > 0)
}

// Call only after checking each share's own permissions. Prefer a live link
// to the corresponding comment when another copy has yet to synchronize.
func taskTraceTeamDistinctNotices(notices []TaskTraceTeamNotification) []TaskTraceTeamNotification {
	index := map[string]int{}
	result := notices[:0]
	for _, n := range notices {
		if taskTraceTeamEventNotice(n.ID) {
			if i, ok := index[n.ID]; ok {
				read := result[i].Read || n.Read
				if !taskTraceTeamResolvedNotice(&result[i]) && taskTraceTeamResolvedNotice(&n) {
					result[i] = n
				}
				result[i].Read = read
				continue
			}
			index[n.ID] = len(result)
		}
		result = append(result, n)
	}
	return result
}

func taskTraceTeamMarkEventsRead(username string, ids map[string]bool) error {
	if len(ids) == 0 {
		return nil
	}
	taskTraceNotificationHistoryMu.Lock()
	defer taskTraceNotificationHistoryMu.Unlock()
	state, err := taskTraceNotificationHistoryLoad(username)
	if err != nil {
		return err
	}
	if state.ReadEvents == nil {
		state.ReadEvents = map[string]bool{}
	}
	changed := false
	for id := range ids {
		if !state.ReadEvents[id] && !state.Dismissed[taskTraceTeamNotificationHistoryKey("", id)] {
			state.ReadEvents[id] = true
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return taskTraceTeamWriteJSON(taskTraceNotificationHistoryPath(username), state)
}

type taskTraceTeamNoticeTarget struct {
	Origin  *taskTraceNoticeOrigin `json:"origin,omitempty"`
	ShareID string                 `json:"share_id"`
	NodeID  string                 `json:"node_id"`
}

func taskTraceTeamGroupArchived(records []taskTraceNotificationHistoryRecord) []taskTraceNotificationHistoryRecord {
	index := map[string]int{}
	result := records[:0]
	for _, r := range records {
		if n := r.Team; n != nil && taskTraceTeamEventNotice(n.ID) {
			if i, ok := index[n.ID]; ok {
				result[i].Alternates = append(result[i].Alternates, taskTraceTeamNoticeTarget{ShareID: n.ShareID, NodeID: n.NodeID, Origin: r.Origin})
				continue
			}
			index[n.ID] = len(result)
		}
		result = append(result, r)
	}
	return result
}

// Cache the manifest once per share and comment markers once per task
// during one history request only. A later request rechecks live access.
type taskTraceTeamHistoryView struct {
	routes    map[[2]string]*taskTraceNoticeRoute
	username  string
	manifests map[string]*TaskTraceTeamManifest
	targets   taskTraceTeamNoticeIndex
}

func newTaskTraceTeamHistoryView(username string) *taskTraceTeamHistoryView {
	return &taskTraceTeamHistoryView{
		routes:    map[[2]string]*taskTraceNoticeRoute{},
		username:  username,
		manifests: map[string]*TaskTraceTeamManifest{},
		targets:   taskTraceTeamNoticeIndex{},
	}
}

// Archive one copy, but keep the other routes to that same event. Resolve
// each against current permissions, never exposing a revoked target.
func (view *taskTraceTeamHistoryView) resolve(s *xorm.Session, team *taskTraceTeamState, record *taskTraceNotificationHistoryRecord) *TaskTraceTeamNotification {
	primary := taskTraceTeamNoticeTarget{ShareID: record.Team.ShareID, NodeID: record.Team.NodeID, Origin: record.Origin}
	var visible *TaskTraceTeamNotification
	for _, target := range append([]taskTraceTeamNoticeTarget{primary}, record.Alternates...) {
		binding := taskTraceTeamFindBinding(team, target.ShareID)
		if binding == nil {
			continue
		}
		manifest, loaded := view.manifests[target.ShareID]
		if !loaded {
			current, err := taskTraceTeamStatusManifest(binding, view.username)
			if !errors.Is(err, errTaskTraceMembershipRemoved) {
				manifest = &current
			}
			view.manifests[target.ShareID] = manifest
		}
		if manifest == nil {
			continue
		}
		n := *record.Team
		n.ShareID, n.NodeID = target.ShareID, target.NodeID
		n.TaskID, n.CommentID = 0, 0
		view.targets.resolve(s, binding, &n)
		if target.Origin != nil && !view.linked(binding, manifest, target.Origin, &n) {
			continue
		}
		if taskTraceTeamNoticeVisible(binding, &n) && taskTraceTeamCanReadNotice(manifest, view.username, &n) {
			visible = &n
			if taskTraceTeamResolvedNotice(&n) {
				break
			}
		}
	}
	return visible
}

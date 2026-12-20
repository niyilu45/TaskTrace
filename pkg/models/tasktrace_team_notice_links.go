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
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"xorm.io/xorm"
)

// Only the owner knows which nodes on separate links represent the same
// local task. Publish opaque node pairs, never task IDs, credentials or paths.
// Keyed by other share ID, then other node ID -> this node ID.
type taskTraceNoticeLinks map[string]map[string]string

func taskTraceNoticeShareID(id string) bool {
	key, err := uuid.Parse(id)
	return err == nil && key != uuid.Nil && id == key.String()
}

func (binding *TaskTraceTeamBinding) noticeLinks(bindings []TaskTraceTeamBinding) taskTraceNoticeLinks {
	if len(bindings) == 0 || !taskTraceNoticeShareID(binding.ShareID) || binding.Repository == "" {
		return nil
	}
	var links taskTraceNoticeLinks
	local := make(map[int64]string, len(binding.NodeTasks))
	for node, id := range binding.NodeTasks {
		if id > 0 && node != "" && !taskTraceTeamTaskDeleted(binding, node) {
			local[id] = node
		}
	}
	for i := range bindings {
		other := &bindings[i]
		if other.ShareID == binding.ShareID || !taskTraceNoticeShareID(other.ShareID) ||
			!taskTraceTeamMembersEqual(binding.Owner, other.Owner) ||
			!strings.EqualFold(filepath.Clean(binding.Repository), filepath.Clean(other.Repository)) {
			continue
		}
		for node, id := range other.NodeTasks {
			if local[id] == "" || node == "" || taskTraceTeamTaskDeleted(other, node) {
				continue
			}
			if links == nil {
				links = taskTraceNoticeLinks{}
			}
			if links[other.ShareID] == nil {
				links[other.ShareID] = map[string]string{}
			}
			links[other.ShareID][node] = local[id]
		}
	}
	return links
}

type taskTraceNoticeOrigin struct {
	ShareID string `json:"share_id"`
	NodeID  string `json:"node_id"`
}

type taskTraceNoticeRoute struct {
	source *TaskTraceTeamManifest
	nodes  map[string]string
}

// Require two live memberships and reciprocal owner mappings. Never follow
// a path supplied by an unimported share or enumerate the repository.
func (links taskTraceNoticeLinks) route(binding *TaskTraceTeamBinding, current *TaskTraceTeamManifest, username, share string) *taskTraceNoticeRoute {
	if len(links[share]) == 0 || !taskTraceNoticeShareID(share) || share == binding.ShareID ||
		current.Schema != taskTraceTeamSchema || current.ShareID != binding.ShareID ||
		current.TokenHash != taskTraceTeamTokenHash(binding.Secret) ||
		!taskTraceTeamMembersEqual(current.Owner, binding.Owner) || !taskTraceTeamContainsMember(current.Members, username) {
		return nil
	}
	dir := taskTraceTeamShareDir(binding.Repository, share)
	var source TaskTraceTeamManifest
	if taskTraceTeamReadJSON(filepath.Join(dir, "manifest.json"), &source) != nil ||
		source.ShareID != share || source.Schema != taskTraceTeamSchema || source.TokenHash == "" ||
		!taskTraceTeamMembersEqual(source.Owner, binding.Owner) || !taskTraceTeamContainsMember(source.Members, username) {
		return nil
	}
	var address taskTraceTeamLinkAddress
	if taskTraceTeamReadJSON(filepath.Join(dir, "share-link.json"), &address) != nil ||
		address.ShareID != share || address.Schema != source.Schema || address.TokenHash != source.TokenHash ||
		!taskTraceTeamMembersEqual(address.Owner, binding.Owner) {
		return nil
	}
	return links.match(binding, current, username, &source, address.NoticeLinks[binding.ShareID])
}

func (links taskTraceNoticeLinks) match(binding *TaskTraceTeamBinding, current *TaskTraceTeamManifest, username string, source *TaskTraceTeamManifest, reverse map[string]string) *taskTraceNoticeRoute {
	nodes := map[string]string{}
	for from, to := range links[source.ShareID] {
		if from != "" && to != "" && reverse[to] == from &&
			binding.NodeTasks[to] > 0 && !taskTraceTeamTaskDeleted(binding, to) &&
			taskTraceTeamCan(source, from, "", username, false) && taskTraceTeamCan(current, to, "", username, false) {
			nodes[from] = to
		}
	}
	if len(nodes) == 0 {
		return nil
	}
	return &taskTraceNoticeRoute{source: source, nodes: nodes}
}

func (route *taskTraceNoticeRoute) pending(name string, dismissed map[string]bool) bool {
	id, ok := strings.CutSuffix(name, ".json")
	return ok && taskTraceTeamEventNotice(id) && !dismissed[taskTraceTeamNotificationHistoryKey(route.source.ShareID, id)]
}

func (route *taskTraceNoticeRoute) retarget(n *TaskTraceTeamNotification, current *TaskTraceTeamManifest, name string) bool {
	node := route.nodes[n.NodeID]
	if node == "" || n.ShareID != route.source.ShareID || n.SharedCommentID == "" || name != n.ID+".json" {
		return false
	}
	n.origin = &taskTraceNoticeOrigin{ShareID: n.ShareID, NodeID: n.NodeID}
	n.NodeID, n.TaskTitle = node, current.Base[node].Title
	return true
}

func (route *taskTraceNoticeRoute) permits(origin *taskTraceNoticeOrigin, n *TaskTraceTeamNotification, username string) bool {
	return route != nil && n.CommentID > 0 && n.NodeID != "" && route.nodes[origin.NodeID] == n.NodeID &&
		taskTraceTeamCan(route.source, origin.NodeID, n.OutstandingID, username, false)
}

func (links taskTraceNoticeLinks) inbox(s *xorm.Session, state *taskTraceTeamState, binding *TaskTraceTeamBinding, current *TaskTraceTeamManifest, username string, visit taskTraceTeamNoticeVisitor) []TaskTraceTeamNotification {
	var notices []TaskTraceTeamNotification
	for share := range links {
		if taskTraceTeamFindBinding(state, share) != nil {
			continue // Directly imported shares have their own visibility and receipts.
		}
		if route := links.route(binding, current, username, share); route != nil {
			notices = append(notices, taskTraceTeamScanInbox(s, binding, username, current, visit, route)...)
		}
	}
	return notices
}

func (view *taskTraceTeamHistoryView) linked(binding *TaskTraceTeamBinding, current *TaskTraceTeamManifest, origin *taskTraceNoticeOrigin, n *TaskTraceTeamNotification) bool {
	key := [2]string{binding.ShareID, origin.ShareID}
	route, loaded := view.routes[key]
	if !loaded {
		_, links := taskTraceTeamBindingAddress(binding)
		route = links.route(binding, current, view.username, origin.ShareID)
		view.routes[key] = route
	}
	return route.permits(origin, n, view.username)
}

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
	"fmt"

	"code.vikunja.io/api/pkg/web"
	"xorm.io/xorm"
)

func taskTraceTeamOwnerTree(name string, snapshots []TaskTraceTeamSnapshot) *TaskTraceTeamSnapshot {
	var owner *TaskTraceTeamSnapshot
	for i := range snapshots {
		next := &snapshots[i]
		if !taskTraceTeamMembersEqual(next.Actor, name) {
			continue
		}
		if owner == nil || next.Updated.After(owner.Updated) || (next.Updated.Equal(owner.Updated) && next.DeviceID > owner.DeviceID) {
			owner = next
		}
	}
	return owner
}

func taskTraceTeamSetSharedParent(s *xorm.Session, id, parent int64) error {
	if _, err := s.ID(id).NoAutoTime().Cols("task_trace_shared_parent_id").
		Update(&Task{TaskTraceSharedParentID: &parent}); err != nil {
		return fmt.Errorf("remember shared task parent: %w", err)
	}
	return nil
}

// A parent created and published together with a move has no local ID yet.
// Only trust a complete readable chain in the owner's snapshot. A missing,
// cyclic or deleted ancestor cannot release a suspended local branch.
func taskTraceIncomingBranch(node string, parents map[string]string, states map[string]TaskTraceTeamTaskState, manifest *TaskTraceTeamManifest, actor string) bool {
	for range MaxTaskHierarchyDepth {
		parent, found := parents[node]
		if !found || states[node].Deleted || !taskTraceTeamCan(manifest, node, "", actor, false) {
			return false
		}
		if node == manifest.RootNode {
			return parent == ""
		}
		node = parent
	}
	return false
}

// A move by the owner changes which branch a deletion covers. Keep that
// information separate from the recipient's local project and parent relation.
func taskTraceTeamReceiveParents(s *xorm.Session, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, actor string, snapshots []TaskTraceTeamSnapshot, states map[string]TaskTraceTeamTaskState) error {
	owner := taskTraceTeamOwnerTree(manifest.Owner, snapshots)
	if owner == nil {
		return nil
	}
	parents, _, err := taskTraceTeamParentLinks(s, binding, true)
	if err != nil {
		return err
	}
	var tree map[string]string
	for i := range owner.Tasks {
		task := &owner.Tasks[i]
		id := binding.NodeTasks[task.NodeID]
		if id == 0 || id == binding.RootTaskID || parents[task.NodeID] == task.ParentNode ||
			!taskTraceTeamCan(manifest, task.NodeID, "", actor, false) {
			continue
		}
		parent := binding.NodeTasks[task.ParentNode]
		if task.ParentNode != "" && (parent == id || !taskTraceTeamCan(manifest, task.ParentNode, "", actor, false)) {
			continue
		}
		if task.ParentNode != "" && parent == 0 {
			if tree == nil {
				tree = make(map[string]string, len(owner.Tasks))
				for j := range owner.Tasks {
					tree[owner.Tasks[j].NodeID] = owner.Tasks[j].ParentNode
				}
				binding.incomingParents = map[string]string{}
			}
			if taskTraceIncomingBranch(task.NodeID, tree, states, manifest, actor) {
				binding.incomingParents[task.NodeID] = task.ParentNode
			}
			continue
		}
		if err := taskTraceTeamSetSharedParent(s, id, parent); err != nil {
			return err
		}
	}
	return nil
}

// Only a local parent in the same project should carry a restored child.
// An intentional cross-project link must survive a delete and undo unchanged.
func (binding *TaskTraceTeamBinding) rememberRestoreParent(s *xorm.Session, node string, task *Task) error {
	delete(binding.RestoreParents, node)
	var parents []TaskRelation
	err := s.Table("task_relations").Alias("r").Select("r.other_task_id").
		Join("INNER", []string{"tasks", "p"}, "p.id = r.other_task_id").
		Where("r.task_id = ? AND r.relation_kind = ? AND p.project_id = ?", task.ID, RelationKindParenttask, task.ProjectID).
		Limit(2).Find(&parents)
	if err != nil {
		return fmt.Errorf("remember local parent on deletion: %w", err)
	}
	if len(parents) == 1 {
		if binding.RestoreParents == nil {
			binding.RestoreParents = map[string]int64{}
		}
		binding.RestoreParents[node] = parents[0].OtherTaskID
	}
	return nil
}

func taskTraceTeamRestoreProjects(s *xorm.Session, a web.Auth, binding *TaskTraceTeamBinding) error {
	var ids []int64
	parents := make(map[int64]int64)
	for node, parent := range binding.RestoreParents {
		if taskTraceTeamTaskDeleted(binding, node) {
			continue
		}
		delete(binding.RestoreParents, node)
		if id := binding.NodeTasks[node]; id > 0 && !binding.DeniedRead[node] {
			parents[id] = parent
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var misplaced []taskTraceTeamPermissionParentRow
	err := taskTraceTeamPermissionParents(s).In("t.id", ids).
		Join("INNER", []string{"tasks", "p"}, "p.id = r.other_task_id").
		Where("t.project_id <> p.project_id AND t.deleted_at IS NULL AND p.deleted_at IS NULL").
		And("t.task_trace_hidden_by = 0 AND p.task_trace_hidden_by = 0").
		Asc("t.id").Find(&misplaced)
	if err != nil {
		return fmt.Errorf("locate restored subtrees: %w", err)
	}
	for _, row := range misplaced {
		if parents[row.TaskID] != row.LocalParentID {
			continue
		}
		if err := taskTraceTeamRestoreProject(s, a, row); err != nil {
			return fmt.Errorf("restore subtree project: %w", err)
		}
	}
	return nil
}

func taskTraceTeamRestoreProject(s *xorm.Session, a web.Auth, row taskTraceTeamPermissionParentRow) error {
	parent, err := GetTaskByIDSimple(s, row.LocalParentID)
	if err != nil {
		return err
	}
	views, err := getViewsForProject(s, parent.ProjectID)
	if err != nil {
		return err
	}
	if len(views) == 0 {
		return nil
	}
	move := TaskTraceMove{
		TaskID:        row.TaskID,
		ParentID:      parent.ID,
		ProjectID:     parent.ProjectID,
		ProjectViewID: views[0].ID,
	}
	allowed, err := move.CanCreate(s, a)
	if err != nil {
		return err
	}
	if !allowed || move.localPlacement == nil || !move.sameParent() || len(move.subtree) == 0 {
		return nil
	}
	// Include concurrent children which were only suspended, but stop at
	// any independently filed descendant or locally hidden copy.
	branch, _, err := taskTraceTeamWalkSubtree(s, move.TaskID, func(task Task) bool {
		return task.ProjectID == move.task.ProjectID && task.TaskTraceHiddenBy == 0
	})
	if err != nil {
		return err
	}
	selected := make(map[int64]bool, len(branch))
	for _, id := range branch {
		selected[id] = true
	}
	var moving []*Task
	for _, task := range move.subtree {
		if selected[task.ID] {
			moving = append(moving, task)
		}
	}
	return move.moveProjectRows(s, a, moving)
}

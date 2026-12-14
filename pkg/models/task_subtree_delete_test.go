// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"path/filepath"
	"testing"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/events"
	"code.vikunja.io/api/pkg/user"
	"github.com/stretchr/testify/require"
)

func taskTraceDeletionTree(t *testing.T) (*user.User, []int64) {
	t.Helper()
	actor, binding, manifest, path := taskTraceSharedParentForSubtask(t, true)
	s := db.NewSession()
	defer s.Close()
	defer events.CleanupPending(s)
	ids := []int64{}
	for index, title := range []string{"Deletion parent", "Deletion child", "Deletion grandchild", "Unrelated sibling"} {
		task := &Task{Title: title, ProjectID: 1}
		if index == 1 || index == 2 {
			task.ParentTaskID = ids[index-1]
		}
		require.NoError(t, task.Create(s, actor))
		ids = append(ids, task.ID)
	}
	// Only the owner deletes shared content. Recipients remove their local
	// view instead (covered by TestTaskTraceImportedLocalView).
	binding.Owner = actor.Username
	manifest.Owner = actor.Username
	for i, permission := range manifest.Permissions["root"] {
		manifest.Permissions["root"][i].Owner = permission.Username == actor.Username
	}
	binding.RootTaskID = ids[0]
	binding.NodeTasks = map[string]int64{"root": ids[0], "child": ids[1], "grandchild": ids[2]}
	manifest.Permissions["child"] = append([]TaskTraceTeamMemberPermission{}, manifest.Permissions["root"]...)
	manifest.Permissions["grandchild"] = append([]TaskTraceTeamMemberPermission{}, manifest.Permissions["root"]...)
	require.NoError(t, taskTraceTeamSaveState(taskTraceTeamState{Schema: taskTraceTeamSchema, Bindings: []TaskTraceTeamBinding{binding}}))
	require.NoError(t, taskTraceTeamWriteJSON(path, &manifest))
	comment := &TaskComment{TaskID: ids[2], Comment: taskTraceTeamOutstandingHTML(map[string]string{"retained": "Retained outstanding item"}, []string{"retained"})}
	require.NoError(t, comment.Create(s, actor))
	require.NoError(t, s.Commit())
	return actor, ids
}

// An owner's own permission cannot be revoked. Model an independently
// shared read-only descendant under an otherwise writable branch.
func taskTraceReadOnlyGrandchild(t *testing.T, actor *user.User, id int64) {
	t.Helper()
	state, err := taskTraceTeamLoadState()
	require.NoError(t, err)
	require.Len(t, state.Bindings, 1)
	delete(state.Bindings[0].NodeTasks, "grandchild")
	binding := TaskTraceTeamBinding{
		ShareID: "imported", Repository: state.Bindings[0].Repository, Owner: "user2",
		Members: []string{"user2", actor.Username}, RootTaskID: id, ProjectID: 1,
		NodeTasks: map[string]int64{"grandchild": id},
	}
	manifest := TaskTraceTeamManifest{
		Schema: taskTraceTeamSchema, ShareID: binding.ShareID, RootNode: "grandchild",
		Owner: binding.Owner, Members: binding.Members,
		Permissions: map[string][]TaskTraceTeamMemberPermission{"grandchild": {
			{Username: binding.Owner, Owner: true, Read: true, Write: true},
			{Username: actor.Username, Read: true},
		}},
	}
	path := filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "manifest.json")
	require.NoError(t, taskTraceTeamWriteJSON(path, &manifest))
	state.Bindings = append(state.Bindings, binding)
	require.NoError(t, taskTraceTeamSaveState(state))
}

func taskTraceDeleteSnapshot(t *testing.T, actor *user.User, id int64) string {
	t.Helper()
	s := db.NewSession()
	defer s.Close()
	defer events.CleanupPending(s)
	task := &Task{ID: id}
	allowed, err := task.CanDelete(s, actor)
	require.NoError(t, err)
	require.True(t, allowed)
	before, supported, err := captureTaskTraceUndo(s, actor, "delete", task)
	require.NoError(t, err)
	require.True(t, supported)
	require.NoError(t, task.Delete(s, actor))
	payload, _, _, changed, err := finishTaskTraceUndo(s, actor, "delete", task, before)
	require.NoError(t, err)
	require.True(t, changed)
	require.NoError(t, s.Commit())
	return payload
}

func TestTaskTraceDeleteSubtreeAndUndo(t *testing.T) {
	actor, ids := taskTraceDeletionTree(t)
	payload := taskTraceDeleteSnapshot(t, actor, ids[1])
	s := db.NewSession()
	defer s.Close()
	for index, id := range ids {
		_, err := GetTaskByIDSimple(s, id)
		if index == 1 || index == 2 {
			require.ErrorAs(t, err, &ErrTaskDoesNotExist{})
		} else {
			require.NoError(t, err)
		}
	}
	list, err := taskTraceReadOutstanding(s, ids[2])
	require.NoError(t, err)
	require.Len(t, list.items, 1)
	require.NoError(t, s.Close())
	restore := db.NewSession()
	defer restore.Close()
	defer events.CleanupPending(restore)
	affected, err := restoreTaskTraceUndo(restore, actor, payload)
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{ids[1], ids[2]}, affected)
	require.NoError(t, restore.Commit())
	for _, id := range ids {
		_, err := GetTaskByIDSimple(restore, id)
		require.NoError(t, err)
	}
}

func TestTaskTraceDeleteSubtreeChecksEveryPermission(t *testing.T) {
	actor, ids := taskTraceDeletionTree(t)
	taskTraceReadOnlyGrandchild(t, actor, ids[2])
	s := db.NewSession()
	defer s.Close()
	task := &Task{ID: ids[1]}
	require.NoError(t, taskTraceUndoTaskWrite(s, actor, ids[1]))
	require.ErrorAs(t, taskTraceUndoTaskWrite(s, actor, ids[2]), &ErrGenericForbidden{})
	allowed, err := task.CanDelete(s, actor)
	require.ErrorAs(t, err, &ErrTaskTraceMoveInvalid{})
	require.False(t, allowed)
	require.ErrorAs(t, task.Delete(s, actor), &ErrTaskTraceMoveInvalid{})
	for _, id := range ids {
		_, err := GetTaskByIDSimple(s, id)
		require.NoError(t, err)
	}
}

func TestTaskTraceDeleteSubtreeUndoRejectsRevokedPermission(t *testing.T) {
	actor, ids := taskTraceDeletionTree(t)
	payload := taskTraceDeleteSnapshot(t, actor, ids[1])
	taskTraceReadOnlyGrandchild(t, actor, ids[2])
	s := db.NewSession()
	defer s.Close()
	_, err := restoreTaskTraceUndo(s, actor, payload)
	require.ErrorAs(t, err, &ErrGenericForbidden{})
	for _, id := range ids[1:3] {
		_, err := GetTaskByIDSimple(s, id)
		require.ErrorAs(t, err, &ErrTaskDoesNotExist{})
	}
}

func TestTaskTraceDeleteSubtreeUndoGuardsLaterRelations(t *testing.T) {
	actor, ids := taskTraceDeletionTree(t)
	payload := taskTraceDeleteSnapshot(t, actor, ids[1])
	s := db.NewSession()
	defer s.Close()
	_, err := s.Insert(&TaskRelation{TaskID: ids[3], OtherTaskID: ids[2], RelationKind: RelationKindRelated, CreatedByID: actor.ID})
	require.NoError(t, err)
	require.NoError(t, s.Commit())
	require.NoError(t, s.Close())
	restore := db.NewSession()
	defer restore.Close()
	_, err = restoreTaskTraceUndo(restore, actor, payload)
	require.ErrorAs(t, err, &ErrTaskTraceUndoConflict{})
}

func TestTaskTraceDeleteSubtreeRejectsCrossProjectLinks(t *testing.T) {
	actor, ids := taskTraceDeletionTree(t)
	s := db.NewSession()
	defer s.Close()
	require.NoError(t, (&TaskRelation{TaskID: ids[2], OtherTaskID: 14, RelationKind: RelationKindSubtask}).Create(s, actor))
	require.NoError(t, s.Commit())
	require.ErrorAs(t, (&Task{ID: ids[1]}).Delete(s, actor), &ErrGenericForbidden{})
	for _, id := range append(ids, 14) {
		_, err := GetTaskByIDSimple(s, id)
		require.NoError(t, err)
	}
}

func TestTaskTraceDeleteSubtreeLeavesUpstreamSemanticsUnchanged(t *testing.T) {
	actor, ids := taskTraceDeletionTree(t)
	t.Setenv("TASKTRACE_TEAM_ROOT", "")
	s := db.NewSession()
	defer s.Close()
	defer events.CleanupPending(s)
	require.NoError(t, (&Task{ID: ids[1]}).Delete(s, actor))
	_, err := GetTaskByIDSimple(s, ids[1])
	require.ErrorAs(t, err, &ErrTaskDoesNotExist{})
	_, err = GetTaskByIDSimple(s, ids[2])
	require.NoError(t, err)
}

func TestTaskTraceDeleteSubtreeRejectsScopeChangesAndOtherRoots(t *testing.T) {
	t.Run("new descendant after permission check", func(t *testing.T) {
		actor, ids := taskTraceDeletionTree(t)
		s := db.NewSession()
		defer s.Close()
		defer events.CleanupPending(s)
		task := &Task{ID: ids[1]}
		allowed, err := task.CanDelete(s, actor)
		require.NoError(t, err)
		require.True(t, allowed)
		added := &Task{Title: "Added during deletion", ProjectID: 1, ParentTaskID: ids[2]}
		require.NoError(t, added.Create(s, actor))
		require.ErrorAs(t, task.Delete(s, actor), &ErrTaskTraceUndoConflict{})
		for _, id := range append(ids, added.ID) {
			_, err := GetTaskByIDSimple(s, id)
			require.NoError(t, err)
		}
	})
	t.Run("descendant also belongs to another root", func(t *testing.T) {
		actor, ids := taskTraceDeletionTree(t)
		s := db.NewSession()
		defer s.Close()
		defer events.CleanupPending(s)
		require.NoError(t, (&TaskRelation{TaskID: ids[3], OtherTaskID: ids[2], RelationKind: RelationKindSubtask}).Create(s, actor))
		require.ErrorAs(t, (&Task{ID: ids[1]}).Delete(s, actor), &ErrGenericForbidden{})
		for _, id := range ids {
			_, err := GetTaskByIDSimple(s, id)
			require.NoError(t, err)
		}
	})
}

func TestTaskTraceDeleteSubtreeUndoSavedFilterPositions(t *testing.T) {
	actor, ids := taskTraceDeletionTree(t)
	s := db.NewSession()
	defer s.Close()
	filter := &SavedFilter{Title: "Subtree filter", OwnerID: actor.ID, Filters: &TaskCollection{}}
	_, err := s.Insert(filter)
	require.NoError(t, err)
	view := &ProjectView{Title: "Filtered tasks", ProjectID: getProjectIDFromSavedFilterID(filter.ID), ViewKind: ProjectViewKindList}
	_, err = s.Insert(view)
	require.NoError(t, err)
	position := &TaskPosition{TaskID: ids[2], ProjectViewID: view.ID, Position: 1234.5}
	_, err = s.Insert(position)
	require.NoError(t, err)
	require.NoError(t, s.Commit())
	require.NoError(t, s.Close())
	payload := taskTraceDeleteSnapshot(t, actor, ids[1])
	restore := db.NewSession()
	defer restore.Close()
	defer events.CleanupPending(restore)
	_, err = restoreTaskTraceUndo(restore, actor, payload)
	require.NoError(t, err)
	require.NoError(t, restore.Commit())
	var recovered TaskPosition
	exists, err := restore.Where("task_id = ? AND project_view_id = ?", ids[2], view.ID).Get(&recovered)
	require.NoError(t, err)
	require.True(t, exists)
	require.InDelta(t, position.Position, recovered.Position, 1e-9, "saved-filter placement must survive deleting and undoing the ancestor")
}

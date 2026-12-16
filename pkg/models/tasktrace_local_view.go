// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"errors"
	"slices"
	"strings"

	"code.vikunja.io/api/pkg/events"
	"code.vikunja.io/api/pkg/user"
	"code.vikunja.io/api/pkg/web"
	"xorm.io/xorm"
)

func taskTraceTeamMappedBinding(state *taskTraceTeamState, taskID int64) *TaskTraceTeamBinding {
	binding, _ := taskTraceTeamDirectBinding(state.Bindings, taskID)
	return binding
}

// Before its first sync, a newly created child belongs to its nearest shared
// ancestor. No network access is needed to recognize the local collaboration.
func taskTraceTeamLocalBinding(s *xorm.Session, state *taskTraceTeamState, taskID int64) (*TaskTraceTeamBinding, error) {
	binding, _, err := taskTraceTeamLocalBindingNode(s, state, taskID)
	return binding, err
}

func taskTraceTeamLocalBindingNode(s *xorm.Session, state *taskTraceTeamState, taskID int64) (*TaskTraceTeamBinding, string, error) {
	if len(state.Bindings) == 0 {
		return nil, "", nil
	}
	for range MaxTaskHierarchyDepth {
		if binding, node := taskTraceTeamDirectBinding(state.Bindings, taskID); binding != nil {
			return binding, node, nil
		}
		var parent TaskRelation
		found, err := s.Where("task_id = ? AND relation_kind = ?", taskID, RelationKindParenttask).
			Asc("other_task_id").Get(&parent)
		if err != nil || !found {
			return nil, "", err
		}
		taskID = parent.OtherTaskID
	}
	return nil, "", nil
}

// Keep the rows and their sync identities intact. A pending local comment or
// edit remains available to the normal sync, including after an offline hide.
func taskTraceSetLocalHidden(s *xorm.Session, a web.Auth, rootID int64, ids []int64) error {
	if _, err := s.In("id", ids).Where("task_trace_hidden_by = 0").NoAutoTime().
		Cols("task_trace_hidden_by").Update(&Task{TaskTraceHiddenBy: rootID}); err != nil {
		return err
	}
	return taskTraceLocalViewChanged(s, a, rootID)
}

func (plan *taskTraceLocalViewPlan) show(s *xorm.Session, a web.Auth) error {
	if len(plan.ids) == 0 {
		return nil
	}
	changed, err := s.In("id", plan.ids).Where("task_trace_hidden_by > 0 AND task_trace_view_pruned = ?", false).NoAutoTime().
		Cols("task_trace_hidden_by").Update(&Task{})
	if err != nil || changed == 0 {
		return err
	}
	return taskTraceLocalViewChanged(s, a, plan.ids[0])
}

func (snap *taskTraceUndoCapture) restoreLocalView(s *xorm.Session, a web.Auth) ([]int64, error) {
	if err := snap.lockScope(s); err != nil {
		return nil, err
	}
	task, err := GetTaskByIDSimple(s, snap.TaskID)
	if err != nil {
		return nil, err
	}
	if task.TaskTraceHiddenBy != snap.TaskID {
		return nil, taskTraceUndoConflict()
	}
	can, err := (&Project{ID: task.ProjectID}).CanWrite(s, a)
	if err = taskTraceUndoRequire(can, err); err != nil {
		return nil, err
	}
	// A pending local view still contains the original private data. Check the
	// current share even if the first sync after removal has not run yet.
	if err := taskTraceRestoreLocalViewFromRepository(s, a, snap.TaskID); err != nil {
		return nil, err
	}
	return snap.scopeTaskIDs(), nil
}

//nolint:gosmopolitan // Display the retry message directly in the TaskTrace UI.
func taskTraceRestoreLocalViewFromRepository(s *xorm.Session, a web.Auth, rootID int64) error {
	if !taskTraceTeamMu.TryLock() {
		return ErrTaskTraceUndoConflict{"团队同步正在进行，请稍后重试。"}
	}
	defer taskTraceTeamMu.Unlock()
	actor, err := user.GetFromAuth(a)
	if err != nil {
		return err
	}
	state, err := taskTraceTeamLoadState()
	if err != nil {
		return err
	}
	binding, err := taskTraceTeamLocalBinding(s, &state, rootID)
	if err != nil {
		return err
	}
	if binding == nil {
		return taskTraceUndoConflict()
	}
	roots := []int64{rootID}
	plan, err := taskTracePlanLocalView(s, &state, binding, actor.Username, roots, rootID)
	if err != nil {
		return err
	}
	if plan.restricted {
		// A local undo already holds the SQLite writer. Never wait for a
		// competing sync, which might itself be waiting for this transaction.
		release, err := taskTraceTeamAcquireShareLockWithin(binding, 0)
		if err != nil {
			return err
		}
		defer release()
		plan, err = taskTracePlanLocalView(s, &state, binding, actor.Username, roots, rootID)
		if err != nil {
			return err
		}
	}
	previous, err := plan.hydrate(s, a, binding, actor.Username, binding.writerDevice(state.DeviceID))
	if err != nil {
		return err
	}
	if err := plan.show(s, a); err != nil {
		return err
	}
	if plan.restricted {
		// As with a link reimport, project the current permissions before the
		// transaction becomes visible. Filtering the cached list alone would
		// look like an unsent deletion of the item and its activity next sync.
		var baseline []*TaskTraceTeamSnapshot
		if previous != nil {
			baseline = append(baseline, previous)
		}
		if err := taskTraceTeamMergeBinding(s, a, &state, binding, actor.Username, baseline...); err != nil {
			return err
		}
	}
	return taskTraceTeamSaveState(state)
}

type taskTraceLocalViewPlan struct {
	ids        []int64
	pruned     taskTraceRemovedViews
	manifest   TaskTraceTeamManifest
	restricted bool
}

// Never clear an entire removal group blindly. A revoked descendant keeps its
// own hidden row (including unpublished edits) until authorized reimport.
// A child not yet synchronized inherits its nearest shared parent's access.
func taskTracePlanLocalView(s *xorm.Session, state *taskTraceTeamState, binding *TaskTraceTeamBinding, actor string, roots []int64, required int64) (*taskTraceLocalViewPlan, error) {
	plan := &taskTraceLocalViewPlan{pruned: taskTraceRemovedViews{}}
	var rows []*Task
	if err := s.In("task_trace_hidden_by", roots).Where("task_trace_hidden_by > 0").Cols("id", "task_trace_view_pruned").Find(&rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 && required == 0 {
		return plan, nil
	}
	if err := taskTraceTeamReadBindingManifest(binding, actor, &plan.manifest); err != nil {
		if errors.Is(err, errTaskTraceMembershipRemoved) {
			return nil, ErrGenericForbidden{}
		}
		return nil, err
	}
	mapped := make(map[int64]string, len(binding.NodeTasks))
	for node, id := range binding.NodeTasks {
		mapped[id] = node
	}
	nodes := map[string]bool{}
	for _, row := range rows {
		node := mapped[row.ID]
		if node == "" {
			parent, inherited, err := taskTraceTeamLocalBindingNode(s, state, row.ID)
			if err != nil {
				return nil, err
			}
			if parent != binding || row.TaskTraceViewPruned {
				continue
			}
			node = inherited
		}
		if !taskTraceTeamCan(&plan.manifest, node, "", actor, false) {
			continue
		}
		nodes[node] = true
		plan.ids = append(plan.ids, row.ID)
		if row.TaskTraceViewPruned {
			plan.pruned[node] = row
		}
	}
	if required != 0 && !slices.Contains(plan.ids, required) {
		return nil, ErrGenericForbidden{}
	}
	for key := range plan.manifest.Permissions {
		node, item, found := strings.Cut(key, taskTraceTeamOutstandingPermissionSeparator)
		if found && nodes[node] && !taskTraceTeamCan(&plan.manifest, node, item, actor, false) {
			plan.restricted = true
			break
		}
	}
	return plan, nil
}

func taskTraceLocalViewChanged(s *xorm.Session, a web.Auth, rootID int64) error {
	task, err := GetTaskByIDSimple(s, rootID)
	if err != nil {
		if IsErrTaskDoesNotExist(err) {
			return nil
		}
		return err
	}
	events.DispatchOnCommit(s, &TaskTraceTaskChangedEvent{Task: &task, Doer: doerFromAuth(s, a)})
	return updateProjectLastUpdated(s, &Project{ID: task.ProjectID})
}

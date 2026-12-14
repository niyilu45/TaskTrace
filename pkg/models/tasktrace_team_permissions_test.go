// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTaskTraceTeamPermissionsProtectSpecialRoles(t *testing.T) {
	permissions := taskTraceTeamNormalizePermissions(
		[]string{"owner", "assignee", "reader"},
		"owner",
		[]string{"assignee"},
		[]TaskTraceTeamMemberPermission{
			{Username: "owner"},
			{Username: "assignee"},
			{Username: "reader", Write: true},
		},
	)

	require.Len(t, permissions, 3)
	byUser := taskTraceTeamPermissionMap(permissions)
	require.True(t, byUser["owner"].Owner)
	require.True(t, byUser["owner"].Read)
	require.True(t, byUser["owner"].Write)
	require.True(t, byUser["assignee"].Assignee)
	require.True(t, byUser["assignee"].Read)
	require.True(t, byUser["assignee"].Write)
	require.True(t, byUser["reader"].Read)
	require.True(t, byUser["reader"].Write)
}

func TestTaskTraceTeamCanNeverDowngradesOwner(t *testing.T) {
	manifest := TaskTraceTeamManifest{
		Owner:   "owner",
		Members: []string{"owner", "member"},
		Permissions: map[string][]TaskTraceTeamMemberPermission{"node": {
			{Username: "owner", Read: false, Write: false},
			{Username: "member", Read: true},
		}},
	}

	require.True(t, taskTraceTeamCan(&manifest, "node", "", "owner", true))
	require.False(t, taskTraceTeamCan(&manifest, "node", "", "member", true))
}

func TestTaskTraceTeamPermissionsDefaultMembersToReadOnly(t *testing.T) {
	permissions := taskTraceTeamNormalizePermissions([]string{"owner", "member"}, "owner", nil, nil)
	byUser := taskTraceTeamPermissionMap(permissions)

	require.True(t, byUser["owner"].Read)
	require.True(t, byUser["owner"].Write)
	require.True(t, byUser["member"].Read)
	require.False(t, byUser["member"].Write)
}

func TestTaskTraceTeamPermissionUpdatesKeepOwnerAndAssigneeWritable(t *testing.T) {
	existing := taskTraceTeamNormalizePermissions(
		[]string{"owner", "assignee", "member"},
		"owner",
		[]string{"assignee"},
		nil,
	)
	updated := taskTraceTeamApplyPermissionUpdates(existing, map[string]TaskTraceTeamPermissionUpdate{
		"owner":    {Username: "owner"},
		"assignee": {Username: "assignee"},
		"member":   {Username: "member", Write: true},
	})
	byUser := taskTraceTeamPermissionMap(updated)
	require.True(t, byUser["owner"].Write)
	require.True(t, byUser["assignee"].Write)
	require.True(t, byUser["member"].Read)
	require.True(t, byUser["member"].Write)
}

func TestTaskTraceTeamPermissionUpdatesAddNewMember(t *testing.T) {
	updated := taskTraceTeamApplyPermissionUpdates(
		[]TaskTraceTeamMemberPermission{{Username: "owner", Read: true, Write: true, Owner: true}},
		map[string]TaskTraceTeamPermissionUpdate{
			"new-member": {Username: "new-member", Write: true},
		},
	)

	byUser := taskTraceTeamPermissionMap(updated)
	require.True(t, byUser["new-member"].Read)
	require.True(t, byUser["new-member"].Write)
}

func TestTaskTraceTeamPermissionsInheritParentDeltaWithoutReplacingChildChoices(t *testing.T) {
	parentBefore := []TaskTraceTeamMemberPermission{
		{Username: "owner", Read: true, Write: true, Owner: true},
		{Username: "changed", Read: true},
		{Username: "unchanged", Read: true},
	}
	parentAfter := []TaskTraceTeamMemberPermission{
		{Username: "owner", Read: true, Write: true, Owner: true},
		{Username: "changed", Read: true, Write: true},
		{Username: "unchanged", Read: true},
		{Username: "new-member", Read: true},
	}
	child := []TaskTraceTeamMemberPermission{
		{Username: "owner", Read: true, Write: true, Owner: true},
		{Username: "changed", Read: true},
		{Username: "unchanged", Read: true, Write: true},
		{Username: "child-only", Read: true, Write: true},
	}

	result := taskTraceTeamInheritPermissions(child, parentAfter, taskTraceTeamChangedPermissionMembers(parentBefore, parentAfter))
	byUser := taskTraceTeamPermissionMap(result)
	require.True(t, byUser["changed"].Write, "a changed parent permission is copied to the child")
	require.True(t, byUser["unchanged"].Write, "an unchanged stronger child permission is preserved")
	require.True(t, byUser["child-only"].Write, "a child-only member is preserved")
	require.True(t, byUser["new-member"].Read, "a new parent member is added to the child")
}

func TestTaskTraceTeamPermissionsKeepChildrenAtLeastAsPermissiveAsParent(t *testing.T) {
	parent := []TaskTraceTeamMemberPermission{{Username: "member", Read: true, Write: true}}
	child := []TaskTraceTeamMemberPermission{{Username: "member"}}

	result := taskTraceTeamInheritPermissions(child, parent, nil)
	byUser := taskTraceTeamPermissionMap(result)
	require.True(t, byUser["member"].Read)
	require.True(t, byUser["member"].Write)
}

func TestTaskTraceTeamPermissionsCopyParentDowngradeWhenItChanged(t *testing.T) {
	parentBefore := []TaskTraceTeamMemberPermission{{Username: "member", Read: true, Write: true}}
	parentAfter := []TaskTraceTeamMemberPermission{{Username: "member", Read: true}}
	child := []TaskTraceTeamMemberPermission{{Username: "member", Read: true, Write: true}}

	result := taskTraceTeamInheritPermissions(child, parentAfter, taskTraceTeamChangedPermissionMembers(parentBefore, parentAfter))
	byUser := taskTraceTeamPermissionMap(result)
	require.True(t, byUser["member"].Read)
	require.False(t, byUser["member"].Write)
}

func TestTaskTraceTeamPermissionsChildAndOutstandingInheritIndependently(t *testing.T) {
	manifest := TaskTraceTeamManifest{
		Owner:   "owner",
		Members: []string{"owner", "member"},
		Permissions: map[string][]TaskTraceTeamMemberPermission{
			"parent": {
				{Username: "owner", Read: true, Write: true, Owner: true},
				{Username: "member", Read: true, Write: true},
			},
		},
	}
	binding := TaskTraceTeamBinding{Members: manifest.Members}
	snapshot := TaskTraceTeamSnapshot{Tasks: []TaskTraceTeamTask{
		{NodeID: "parent", Owner: "owner"},
		{NodeID: "child", ParentNode: "parent", Owner: "owner", Outstanding: `<ul><li data-id="pending">Follow up</li></ul>`},
	}}

	changed, err := taskTraceTeamReconcileManifestPermissions(nil, &binding, &manifest, snapshot, "member")
	require.NoError(t, err)
	require.True(t, changed)
	require.True(t, taskTraceTeamCan(&manifest, "child", "", "member", true))
	require.True(t, taskTraceTeamCan(&manifest, "child", "pending", "member", true))

	child := manifest.Permissions["child"]
	child[1].Write = false
	manifest.Permissions["child"] = child
	require.False(t, taskTraceTeamCan(&manifest, "child", "", "member", true))
	require.True(t, taskTraceTeamCan(&manifest, "child", "pending", "member", true), "outstanding item keeps its inherited copy")
}

func TestTaskTraceTeamPermissionsPreventReadOnlySnapshotWrites(t *testing.T) {
	manifest := TaskTraceTeamManifest{
		Members: []string{"owner", "reader"},
		Permissions: map[string][]TaskTraceTeamMemberPermission{
			"node": {
				{Username: "owner", Read: true, Write: true, Owner: true},
				{Username: "reader", Read: true, Write: false},
			},
		},
	}
	previous := TaskTraceTeamSnapshot{Tasks: []TaskTraceTeamTask{{
		NodeID: "node", Title: "Original", Updated: time.Now().Add(-time.Hour),
	}}}
	current := TaskTraceTeamSnapshot{Tasks: []TaskTraceTeamTask{{
		NodeID: "node", Title: "Unauthorized edit", Updated: time.Now(),
	}}}

	taskTraceTeamProtectSnapshotPermissions(&current, &previous, &manifest, "reader")
	require.Len(t, current.Tasks, 1)
	require.Equal(t, "Original", current.Tasks[0].Title)
}

func TestTaskTraceTeamPermissionProtectionKeepsEveryAttachmentSource(t *testing.T) {
	one := TaskTraceTeamAttachment{ID: "same-content", SourceTaskID: 1, SourceAttachmentID: 10}
	two := TaskTraceTeamAttachment{ID: "same-content", SourceTaskID: 2, SourceAttachmentID: 20}

	merged := taskTraceTeamMergeAttachmentMetadata([]TaskTraceTeamAttachment{one}, []TaskTraceTeamAttachment{two})
	require.Len(t, merged, 2, "permission filtering must retain each source URL for identical image content")
	require.ElementsMatch(t, []TaskTraceTeamAttachment{one, two}, merged)
}

func TestTaskTraceTeamPermissionsReadOnlyMemberCannotBecomeAssigneeOrAddChild(t *testing.T) {
	manifest := TaskTraceTeamManifest{
		Owner:   "owner",
		Members: []string{"owner", "reader"},
		Permissions: map[string][]TaskTraceTeamMemberPermission{
			"root": {
				{Username: "owner", Read: true, Write: true, Owner: true},
				{Username: "reader", Read: true},
			},
		},
	}
	binding := TaskTraceTeamBinding{Members: manifest.Members}
	snapshot := TaskTraceTeamSnapshot{Tasks: []TaskTraceTeamTask{
		{NodeID: "root", Owner: "owner", Assignees: []string{"reader"}},
		{NodeID: "unauthorized-child", ParentNode: "root", Owner: "reader"},
	}}

	_, err := taskTraceTeamReconcileManifestPermissions(nil, &binding, &manifest, snapshot, "reader")
	require.NoError(t, err)
	require.False(t, taskTraceTeamCan(&manifest, "root", "", "reader", true))
	require.Empty(t, manifest.Permissions["unauthorized-child"])
	root := taskTraceTeamPermissionMap(manifest.Permissions["root"])
	require.False(t, root["reader"].Assignee)
}

func TestTaskTraceTeamPermissionsIgnoreReadOnlyRemoteTaskFields(t *testing.T) {
	manifest := TaskTraceTeamManifest{
		Owner:   "owner",
		Members: []string{"owner", "reader"},
		Permissions: map[string][]TaskTraceTeamMemberPermission{
			"node": {
				{Username: "owner", Read: true, Write: true, Owner: true},
				{Username: "reader", Read: true},
			},
		},
	}
	binding := TaskTraceTeamBinding{Base: map[string]TaskTraceTeamBase{
		"node": {Title: "Trusted", Description: "Trusted description", Status: TaskStatusTodo},
	}}
	snapshots := []TaskTraceTeamSnapshot{{Actor: "reader", Tasks: []TaskTraceTeamTask{{
		NodeID: "node", Title: "Unauthorized", Description: "Unauthorized description", Status: TaskStatusDone,
	}}}}

	filtered := taskTraceTeamFilterSnapshotsPermissions(snapshots, &binding, &manifest)
	require.Len(t, filtered, 1)
	require.Len(t, filtered[0].Tasks, 1)
	require.Equal(t, "Trusted", filtered[0].Tasks[0].Title)
	require.Equal(t, "Trusted description", filtered[0].Tasks[0].Description)
	require.Equal(t, TaskStatusTodo, filtered[0].Tasks[0].Status)
}

func TestTaskTraceTeamPermissionsAllowIndependentOutstandingWrite(t *testing.T) {
	manifest := TaskTraceTeamManifest{
		Members: []string{"owner", "reader"},
		Permissions: map[string][]TaskTraceTeamMemberPermission{
			"node": {
				{Username: "owner", Read: true, Write: true, Owner: true},
				{Username: "reader", Read: true},
			},
			"node/outstanding/pending": {
				{Username: "owner", Read: true, Write: true, Owner: true},
				{Username: "reader", Read: true, Write: true},
			},
		},
	}
	previous := TaskTraceTeamSnapshot{Tasks: []TaskTraceTeamTask{{
		NodeID: "node", Title: "Trusted", Outstanding: `<ul><li data-id="pending" data-priority="7">Old item</li></ul>`,
	}}}
	current := TaskTraceTeamSnapshot{Tasks: []TaskTraceTeamTask{{
		NodeID: "node", Title: "Unauthorized title", Outstanding: `<ul><li data-id="pending" data-priority="2">Updated item</li></ul>`,
	}}}

	taskTraceTeamProtectSnapshotPermissions(&current, &previous, &manifest, "reader")
	require.Equal(t, "Trusted", current.Tasks[0].Title)
	items, _ := taskTraceTeamOutstandingItems(current.Tasks[0].Outstanding)
	require.Contains(t, items["pending"], "Updated item")
	require.Equal(t, map[string]string{"pending": "2"}, taskTraceTeamOutstandingPriorities(current.Tasks[0].Outstanding))
}

func TestTaskTraceTeamOtherReadableBinding(t *testing.T) {
	parent := TaskTraceTeamBinding{ShareID: "parent", NodeTasks: map[string]int64{"child": 14}}
	child := TaskTraceTeamBinding{ShareID: "child", NodeTasks: map[string]int64{"root": 14}, LastSync: time.Now()}
	state := taskTraceTeamState{Bindings: []TaskTraceTeamBinding{child, parent}}
	require.True(t, taskTraceOtherReadableBinding(&state, &parent, 14, "member"))
	state.Bindings[0].DeniedRead = map[string]bool{"root": true}
	require.False(t, taskTraceOtherReadableBinding(&state, &parent, 14, "member"))
	state.Bindings[0].Owner = "member"
	require.True(t, taskTraceOtherReadableBinding(&state, &parent, 14, "member"))
	require.False(t, taskTraceOtherReadableBinding(&state, &parent, 55, "member"))
}

func TestTaskTraceTeamLostSnapshotWithPendingEdit(t *testing.T) {
	manifest := TaskTraceTeamManifest{Owner: "alice", Members: []string{"alice", "bob"}}
	raw := TaskTraceTeamSnapshot{Actor: "bob", Tasks: []TaskTraceTeamTask{{NodeID: "node", Title: "queued"}}}
	binding := TaskTraceTeamBinding{Base: map[string]TaskTraceTeamBase{"node": {Title: "base"}}}
	pending := map[string]bool{}
	require.False(t, taskTraceProtectPendingEdits(raw, raw, nil, &manifest, &binding, pending), "new import has nothing to publish")
	binding.LastSync = time.Now()
	require.True(t, taskTraceProtectPendingEdits(raw, raw, nil, &manifest, &binding, pending))
	require.True(t, pending["node"])
}

func TestTaskTraceTeamRestrictedItemSharedImage(t *testing.T) {
	manifest := TaskTraceTeamManifest{Owner: "owner", Members: []string{"owner", "reader"}, Permissions: map[string][]TaskTraceTeamMemberPermission{
		"root/outstanding/private": {{Username: "reader"}},
	}}
	task := TaskTraceTeamTask{NodeID: "root",
		Outstanding: `<ul><li data-id="private"><img src="tasktrace-team-attachment:one"/><img src="tasktrace-team-attachment:two"/></li></ul>`,
		Description: `<img src="tasktrace-team-attachment:two"/>`,
		Attachments: []TaskTraceTeamAttachment{{ID: "one"}, {ID: "two"}, {ID: "other"}},
	}
	original := TaskTraceTeamSnapshot{Tasks: []TaskTraceTeamTask{task}}
	views := []TaskTraceTeamSnapshot{original}
	hidden := taskTraceTeamFilterPrivateItems(views, &manifest, "reader")
	require.True(t, hidden["root"]["one"])
	require.False(t, hidden["root"]["two"])
	require.Len(t, original.Tasks[0].Attachments, 3)
	require.Equal(t, task.Attachments[1:], views[0].Tasks[0].Attachments)
}

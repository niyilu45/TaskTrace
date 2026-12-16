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

package apiv2

import (
	"testing"

	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/user"

	"github.com/stretchr/testify/require"
)

func TestTaskTraceAtomicPatchSnapshot(t *testing.T) {
	const contentType = "application/json-patch+json"
	ordinary := taskPatchRequiresDetails(contentType, []byte(`[{"op":"test","path":"/hex_color","value":""},{"op":"replace","path":"/hex_color","value":"abcdef"}]`))
	require.False(t, ordinary)
	detailed := taskPatchRequiresDetails(contentType, []byte(`[{"op":"test","path":"/attachments/0/id","value":1}]`))
	require.True(t, detailed)

	body := taskReadOneBody{Task: models.Task{
		Assignees:   []*user.User{{ID: 10}, {ID: 20}},
		Attachments: []*models.TaskAttachment{{ID: 1}, {ID: 2}},
		Reminders:   []*models.TaskReminder{{RepeatRule: "old"}},
	}}
	snapshot := func(full bool) string {
		attempt := taskPatchAttempt{full: full}
		data, err := attempt.snapshot(body)
		require.NoError(t, err)
		return string(data)
	}
	before, exact := snapshot(false), snapshot(true)
	body.Attachments[0], body.Attachments[1] = body.Attachments[1], body.Attachments[0]
	require.Equal(t, before, snapshot(false))
	require.NotEqual(t, exact, snapshot(true))
	body.Assignees[0], body.Assignees[1] = body.Assignees[1], body.Assignees[0]
	require.Equal(t, before, snapshot(false))
	body.Assignees[0].ID++
	require.NotEqual(t, before, snapshot(false))
	body.Assignees[0].ID--
	body.Reminders[0].RepeatRule = "updated"
	require.NotEqual(t, before, snapshot(false))
}

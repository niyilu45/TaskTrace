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
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTaskTraceDiscussionMerge(t *testing.T) {
	for _, tc := range []struct {
		name     string
		original string
		edits    []string
		want     string
	}{
		{"separate paragraphs", "<p>A</p><p>B</p>", []string{"<p>x</p><p>B</p>", "<p>A</p><p>y</p>"}, "<p>x</p><p>y</p>"},
		{"replace after removal", "<p>A</p><p>B</p><p>C</p>", []string{"<p>A</p><p>C</p>", "<p>A</p><p>B</p><p>z</p>"}, "<p>A</p><p>z</p>"},
		{"same location", "<p>Start</p><p>Old</p><p>End</p>", []string{"<p>Start</p><p>X</p><p>End</p>", "<p>Start</p><p>Y</p><p>End</p>"}, "<p>Start</p><p>X</p><p>Y</p><p>End</p>"},
		{"keep table intact", "", []string{"<p>top</p><table><tbody><tr><td>left</td></tr></tbody></table>", "<p>top</p><p>right</p>"}, "<p>top</p><table><tbody><tr><td>left</td></tr></tbody></table><p>right</p>"},
		{"complementary removals", "<p>A</p><p>B</p>", []string{"<p>A</p>", "<p>B</p>"}, "<p>A</p><p>B</p>"},
		{"plain text", "start", []string{"first", "second"}, "first<br>second"},
		{"insertions", "<p>middle</p>", []string{"<p>left</p><p>middle</p>", "<p>middle</p><p>right</p>"}, "<p>left</p><p>middle</p><p>right</p>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, taskTraceCombineDiscussion(tc.original, tc.edits))
		})
	}
}

func TestTaskTraceDiscussionClock(t *testing.T) {
	stamp := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	event := func(id, device, text string, when time.Time, count uint64) TaskTraceTeamSnapshot {
		comment := TaskTraceTeamComment{ID: id, Author: "writer", Body: taskTraceTeamAddMarker(text, id, "writer"), Created: stamp, Updated: when}
		if count > 0 {
			comment.Edits = taskTraceDiscussionEdits{device: count}
		}
		return TaskTraceTeamSnapshot{DeviceID: device, Tasks: []TaskTraceTeamTask{{NodeID: "one", Comments: []TaskTraceTeamComment{comment}}}}
	}
	read := func(snapshot TaskTraceTeamSnapshot) TaskTraceTeamComment {
		return snapshot.Tasks[0].Comments[0]
	}
	old := event("c", "B", "<p>old</p>", stamp, 1)
	first := event("c", "A", "<p>one</p>", stamp.Add(time.Hour), 0)
	second := event("c", "B", "<p>two</p>", stamp.Add(time.Minute), 0)
	taskTraceTeamReconcileLocalCommentEvents(&first, &old, stamp)
	taskTraceTeamReconcileLocalCommentEvents(&second, &old, stamp)
	require.Equal(t, taskTraceDiscussionEdits{"B": 1}, read(old).Edits, "do not mutate the recovery journal")
	views := []TaskTraceTeamSnapshot{old, first, second}
	combined := taskTraceTeamLatestCommentEventSnapshot(views, nil, &old)
	slices.Reverse(views)
	require.Equal(t, combined, taskTraceTeamLatestCommentEventSnapshot(views, nil, &old))
	require.Equal(t, taskTraceDiscussionEdits{"B": 2, "A": 1}, read(combined).Edits)
	require.Equal(t, "<p>one</p><p>two</p>", taskTraceTeamCommentContent(read(combined).Body))
	require.True(t, read(combined).Updated.After(read(first).Updated))
	require.Equal(t, combined, taskTraceTeamLatestCommentEventSnapshot(append(views, combined), nil, &old))

	same := event("c", "C", "<p>two</p>", stamp.Add(time.Minute), 1)
	dedup := taskTraceTeamLatestCommentEventSnapshot([]TaskTraceTeamSnapshot{second, same}, nil, nil)
	require.Equal(t, "<p>two</p>", taskTraceTeamCommentContent(read(dedup).Body))
	require.Equal(t, taskTraceDiscussionEdits{"C": 1, "B": 2}, read(dedup).Edits)

	deleted := TaskTraceTeamSnapshot{DeviceID: "D", Tasks: []TaskTraceTeamTask{{NodeID: "one"}}}
	taskTraceTeamReconcileLocalCommentEvents(&deleted, &old, stamp)
	removed := taskTraceTeamLatestCommentEventSnapshot(append(views, deleted), nil, &old)
	require.True(t, read(removed).Deleted)
	require.Empty(t, read(removed).Body)
	undo := event("c", "D", "<p>restored</p>", stamp, 0)
	taskTraceTeamReconcileLocalCommentEvents(&undo, &removed, stamp)
	require.False(t, read(undo).Deleted)
	require.Equal(t, uint64(2), read(undo).Edits["D"])
	require.Equal(t, read(undo), read(taskTraceTeamLatestCommentEventSnapshot([]TaskTraceTeamSnapshot{first, second, removed, deleted, undo}, nil, &removed)))
}

func TestTaskTraceDiscussionRemappedPictureIsNotAnEdit(t *testing.T) {
	makeSnapshot := func(path string, id int64) TaskTraceTeamSnapshot {
		return TaskTraceTeamSnapshot{DeviceID: "A", Tasks: []TaskTraceTeamTask{{
			NodeID: "one", Attachments: []TaskTraceTeamAttachment{{ID: "hash", SourceTaskID: 8, SourceAttachmentID: id}},
			Comments: []TaskTraceTeamComment{{ID: "c", Body: `<p><img src="` + path + `"></p>`, Edits: taskTraceDiscussionEdits{"B": 7}}},
		}}}
	}
	old := makeSnapshot("/api/v2/tasks/8/attachments/9", 9)
	next := makeSnapshot("/api/v1/tasks/8/attachments/10", 10)
	taskTraceTeamReconcileLocalCommentEvents(&next, &old, time.Now())
	require.Equal(t, old.Tasks[0].Comments[0].Edits, next.Tasks[0].Comments[0].Edits)
}

func TestTaskTraceDiscussionLegacyAndRevertedEdits(t *testing.T) {
	stamp := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	snapshot := func(device, body string, delay time.Duration) TaskTraceTeamSnapshot {
		return TaskTraceTeamSnapshot{DeviceID: device, Tasks: []TaskTraceTeamTask{{NodeID: "one", Comments: []TaskTraceTeamComment{{
			ID: "c", Author: "writer", Body: taskTraceTeamAddMarker("<p>"+body+"</p>", "c", "writer"), Created: stamp, Updated: stamp.Add(delay),
		}}}}}
	}
	original := snapshot("me", "original", 0)
	current := snapshot("me", "new local", time.Minute)
	remote := snapshot("old", "new remote", 2*time.Minute)
	taskTraceTeamReconcileLocalCommentEvents(&current, &original, stamp)
	for _, delay := range []time.Duration{time.Second, 2 * time.Minute} {
		remote.Tasks[0].Comments[0].Updated = stamp.Add(delay)
		combined := taskTraceTeamLatestCommentEventSnapshot([]TaskTraceTeamSnapshot{current, remote}, nil, &original)
		result := combined.Tasks[0].Comments[0]
		require.Contains(t, result.Body, "new local")
		require.Contains(t, result.Body, "new remote")
		require.NotContains(t, result.Body, "original")
		require.True(t, result.Updated.After(stamp.Add(delay)))
	}
	// Receiving the old peer's next edit after publishing ours is sequential.
	followup := taskTraceTeamLatestCommentEventSnapshot([]TaskTraceTeamSnapshot{current, remote}, nil, &current)
	require.Equal(t, remote.Tasks[0].Comments[0].Body, followup.Tasks[0].Comments[0].Body)
	unchanged := snapshot("me", "original", 3*time.Minute)
	reverted := taskTraceTeamReconcileLocalCommentEvents(&unchanged, &original, stamp)
	require.Equal(t, stamp, reverted["one"]["c"])
	require.Equal(t, stamp, unchanged.Tasks[0].Comments[0].Updated)
	followup = taskTraceTeamLatestCommentEventSnapshot([]TaskTraceTeamSnapshot{unchanged, remote}, nil, &original)
	require.Equal(t, remote.Tasks[0].Comments[0].Body, followup.Tasks[0].Comments[0].Body)
}

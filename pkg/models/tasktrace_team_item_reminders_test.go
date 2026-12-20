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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTaskTraceSharedWeeklySchedules(t *testing.T) {
	const stamp = "2030-01-07T01:00:00Z"
	const rule = `{"weekdays":[1,3,5],"startDate":"2030-01-07","endDate":"2030-03-31","time":"09:00"}`
	schedule := func(due, repeat string) string {
		value := `<span data-tasktrace-outstanding-state="true" hidden` + taskTraceScheduleAttributes(due, repeat) + `></span>Item`
		return parseTeamItemParts(value).fields[itemReminder]
	}
	base := schedule(stamp, rule)
	weekly := func(times string) string {
		return schedule(stamp, strings.TrimSuffix(rule, "}")+`,"times":{`+times+`}}`)
	}
	wed := weekly(`"3":"10:00"`)
	fri := weekly(`"5":"11:00"`)
	both := weekly(`"3":"10:00","5":"11:00"`)
	t.Run("EquivalentAndUnknownFormats", func(t *testing.T) {
		other := `{"time":"09:00","weekdays":[5,1,3,1],"endDate":"2030-03-31","startDate":"2030-01-07","times":{"1":"09:00"}}`
		require.Equal(t, base, schedule("2030-01-07T09:00:00.0000000+08:00", other))
		require.NotEqual(t, base, schedule("2030-01-07T01:00:00.000000001Z", rule))
		require.Equal(t, schedule("2030-01-07T09:00:00+08:00", ""), schedule(stamp, ""))
		for _, unknown := range []string{
			"weekly", "{", strings.TrimSuffix(rule, "}") + `,"exceptions":["2030-03-04"]}`,
			strings.ReplaceAll(rule, "[1,3,5]", "[1,null,5]"),
			strings.TrimSuffix(rule, "}") + `,"times":null}`,
		} {
			value := schedule(stamp, unknown)
			require.Equal(t, taskTraceScheduleAttributes(stamp, unknown), value)
			_, ok := taskTracePlanWeeklyTimes(value, []taskTraceParagraphEdit{{base, wed}})
			require.False(t, ok)
		}
	})
	t.Run("SubNanosecondSchedules", func(t *testing.T) {
		const exact = "2030-01-07T01:00:00.123456789Z"
		const precise = "2030-01-07T09:00:00.1234567894+08:00"
		require.Equal(t, schedule(exact, rule), schedule("2030-01-07T09:00:00.1234567890+08:00", rule))
		for _, repeat := range []string{"", rule} {
			value := schedule(precise, repeat)
			require.Equal(t, taskTraceScheduleAttributes(precise, repeat), value)
			require.NotEqual(t, schedule(exact, repeat), value)
			_, ok := taskTracePlanWeeklyTimes(value, []taskTraceParagraphEdit{{base, wed}})
			require.False(t, ok)
		}
	})
	t.Run("IndependentWritersAndReceipt", func(t *testing.T) {
		for _, pair := range [][2]string{{wed, fri}, {fri, wed}} {
			plan, ok := taskTracePlanWeeklyTimes(base, []taskTraceParagraphEdit{{base, pair[0]}, {base, pair[1]}})
			require.True(t, ok)
			require.False(t, plan.disputed)
			require.Equal(t, both, plan.base)
		}
		row := func(schedule string) string {
			return `<span data-tasktrace-outstanding-state="true" hidden` + schedule + `></span>Title`
		}
		snapshot := TaskTraceTeamSnapshot{Base: map[string]TaskTraceTeamBase{"root": {
			Outstanding: taskTraceTeamOutstandingHTML(map[string]string{"one": row(base)}, nil),
		}}}
		task := TaskTraceTeamTask{NodeID: "root"}
		require.True(t, taskTraceItemDeltaMatches(snapshot, task, "outstanding:one", row(wed), row(both), new(taskTraceMergedText)))
		require.False(t, taskTraceItemDeltaMatches(snapshot, task, "outstanding:one", row(wed), row(fri), new(taskTraceMergedText)))
	})
	t.Run("ConcurrentWeekdayAndOtherDay", func(t *testing.T) {
		later := weekly(`"3":"11:00","5":"11:00"`)
		plan, ok := taskTracePlanWeeklyTimes(wed, []taskTraceParagraphEdit{{base, later}})
		require.True(t, ok)
		require.True(t, plan.disputed)
		require.True(t, plan.sharedChoice)
		require.Equal(t, both, plan.base)
		require.Equal(t, []string{later}, plan.choices)
		for _, replacement := range []string{"", schedule(stamp, ""), schedule(stamp, strings.ReplaceAll(rule, "03-31", "04-30")),
			schedule(stamp, strings.ReplaceAll(rule, "[1,3,5]", "[1,3]")), schedule(stamp, strings.ReplaceAll(rule, "09:00", "08:00"))} {
			_, ok = taskTracePlanWeeklyTimes(wed, []taskTraceParagraphEdit{{base, replacement}})
			require.False(t, ok)
		}
	})
}

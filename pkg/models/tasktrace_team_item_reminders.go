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
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// Compare only schedules understood by this client. Do not discard fields
// added by a newer version, or guess the meaning of a damaged rule.
func taskTraceKnownWeeklyRule(raw string) *reminderRepeatRule {
	rule, err := parseReminderRepeatRule(raw)
	if err != nil {
		return nil
	}
	var keys map[string]any
	if json.Unmarshal([]byte(raw), &keys) != nil {
		return nil
	}
	for key, value := range keys {
		// Decoding null into an int invents Sunday, and a null times map
		// silently removes the invalid override. Neither client accepts these.
		if value == nil {
			return nil
		}
		switch key {
		case "weekdays":
			days, ok := value.([]any)
			if !ok || slices.Contains(days, nil) {
				return nil
			}
		case "startDate", "endDate", "time", "times":
		default:
			return nil
		}
	}
	return rule
}

func taskTraceScheduleAttributes(stamp, repeat string) string {
	var result string
	if stamp != "" {
		result = ` data-reminder="` + html.EscapeString(stamp) + `"`
	}
	if repeat != "" {
		result += ` data-reminder-repeat="` + html.EscapeString(repeat) + `"`
	}
	return result
}

// time.Parse accepts fractions longer than nine digits but truncates them.
// Treat unrepresentable instants as opaque so merging an unrelated note
// cannot change the key used by a client's snooze or dismissal.
func taskTraceReminderInstant(stamp string) (time.Time, bool) {
	due, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return time.Time{}, false
	}
	if i := strings.IndexAny(stamp, ".,"); i >= 0 {
		fraction := stamp[i+1:]
		if zone := strings.IndexAny(fraction, "Z+-"); zone >= 0 {
			fraction = fraction[:zone]
		}
		if len(strings.TrimRight(fraction, "0")) > 9 {
			return time.Time{}, false
		}
	}
	return due, true
}

// Normalize only the merge inputs. Keep wire fingerprints and dismissal
// receipts intact, including unknown legacy formats.
func taskTraceComparableSchedule(node *html.Node) string {
	stamp, repeat := taskTraceAttribute(node, "data-reminder"), taskTraceAttribute(node, "data-reminder-repeat")
	if stamp == "" && repeat == "" {
		return ""
	}
	due, ok := taskTraceReminderInstant(stamp)
	if !ok {
		return taskTraceScheduleAttributes(stamp, repeat)
	}
	if repeat != "" {
		rule := taskTraceKnownWeeklyRule(repeat)
		if rule == nil {
			return taskTraceScheduleAttributes(stamp, repeat)
		}
		var err error
		repeat, err = rule.canonical()
		if err != nil {
			return taskTraceScheduleAttributes(stamp, taskTraceAttribute(node, "data-reminder-repeat"))
		}
	}
	return taskTraceScheduleAttributes(due.UTC().Format(time.RFC3339Nano), repeat)
}

// The absolute first occurrence belongs to its weekday. Preserve that pair
// from a real client, never recompute the time in the syncing computer's zone.
type taskTraceWeekdayTime struct {
	clock, firstOccurrence string
}

type taskTraceWeek [7]taskTraceWeekdayTime

func taskTraceWeekFromSchedule(value string) (*reminderRepeatRule, taskTraceWeek, bool) {
	var week taskTraceWeek
	if !strings.Contains(value, "data-reminder-repeat=") {
		return nil, week, false
	}
	_, nodes := taskTraceTeamOutstandingNodes(`<li data-id="item"` + value + `></li>`)
	if len(nodes) != 1 {
		return nil, week, false
	}
	stamp := taskTraceAttribute(nodes[0], "data-reminder")
	if _, ok := taskTraceReminderInstant(stamp); !ok {
		return nil, week, false
	}
	rule := taskTraceKnownWeeklyRule(taskTraceAttribute(nodes[0], "data-reminder-repeat"))
	if rule == nil {
		return nil, week, false
	}
	start, _ := time.Parse("2006-01-02", rule.StartDate)
	first := int(start.Weekday())
	for _, day := range rule.Weekdays {
		week[day].clock = rule.Time
		if clock := rule.Times[strconv.Itoa(day)]; clock != "" {
			week[day].clock = clock
		}
	}
	for week[first].clock == "" {
		first = (first + 1) % len(week)
	}
	week[first].firstOccurrence = stamp
	return rule, week, true
}

func (week taskTraceWeek) render(template *reminderRepeatRule) string {
	rule := *template
	rule.Times = make(map[string]string)
	var stamp string
	for day, value := range week {
		if value.firstOccurrence != "" {
			stamp = value.firstOccurrence
		}
		if value.clock != "" && value.clock != rule.Time {
			rule.Times[strconv.Itoa(day)] = value.clock
		}
	}
	raw, _ := rule.canonical()
	return taskTraceScheduleAttributes(stamp, raw)
}

// Only split per-weekday overrides on a fixed calendar. Changing the range,
// weekdays, default time, or removing the reminder still requires choosing
// the entire schedule. Every disputed choice includes all independent edits.
func taskTracePlanWeeklyTimes(shared string, changes []taskTraceParagraphEdit) (taskTraceParagraphPlan, bool) {
	var plan taskTraceParagraphPlan
	template, base, ok := taskTraceWeekFromSchedule(shared)
	if !ok {
		return plan, false
	}
	read := func(value string) (taskTraceWeek, bool) {
		rule, week, valid := taskTraceWeekFromSchedule(value)
		return week, valid && rule.StartDate == template.StartDate && rule.EndDate == template.EndDate &&
			rule.Time == template.Time && slices.Equal(rule.Weekdays, template.Weekdays)
	}
	merged := base
	var disputed [7]bool
	type edit struct{ before, after taskTraceWeek }
	edits := make([]edit, len(changes))
	for i, change := range changes {
		before, validBefore := read(change.before)
		after, validAfter := read(change.after)
		if !validBefore || !validAfter {
			return taskTraceParagraphPlan{}, false
		}
		edits[i] = edit{before, after}
		for day, value := range after {
			if value == before[day] || value == base[day] {
				continue
			}
			if before[day] != base[day] {
				plan.sharedChoice = true
				disputed[day] = true
			} else if merged[day] != base[day] && merged[day] != value {
				disputed[day] = true
			}
			merged[day] = value
		}
	}
	for day, conflict := range disputed {
		if conflict {
			merged[day] = base[day]
			plan.disputed = true
		}
	}
	plan.base = merged.render(template)
	if plan.disputed {
		for _, change := range edits {
			option := merged
			for day, conflict := range disputed {
				if conflict && change.after[day] != change.before[day] {
					option[day] = change.after[day]
				}
			}
			plan.choices = append(plan.choices, option.render(template))
		}
	}
	return plan, true
}

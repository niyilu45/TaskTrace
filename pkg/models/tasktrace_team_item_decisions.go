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
	"errors"
	"strings"
)

// These indices match teamItemParts. A reminder and its recurrence are one
// schedule. The completion timestamp always travels with the completed flag.
var taskTraceItemChoiceNames = [itemFields]string{"content", "note", "done", "completion", "reminder"}

// Keep whole-row choices for additions, deletions and single-field disputes.
// For multiple disputes the user can keep a title from one writer and a note
// from another without losing an already merged progress or reminder change.
func (conflict TaskTraceTeamConflict) itemChoices() ([]string, []teamItemParts) {
	if !strings.HasPrefix(conflict.Field, "outstanding:") || conflict.Base == "" || len(conflict.Options) == 0 {
		return nil, nil
	}
	versions := make([]teamItemParts, 1, len(conflict.Options)+1)
	versions[0] = parseTeamItemParts(conflict.Base)
	var different [itemFields]bool
	for _, option := range conflict.Options {
		if option.Value == "" {
			return nil, nil
		}
		version := parseTeamItemParts(option.Value)
		versions = append(versions, version)
		for i, value := range version.fields {
			if value != versions[0].fields[i] {
				different[i] = true
			}
		}
	}
	var names []string
	for i, changed := range different {
		if changed {
			names = append(names, taskTraceItemChoiceNames[i])
		}
	}
	if len(names) < 2 {
		return nil, nil
	}
	return names, versions
}

// Never accept reconstructed HTML, preview URLs or unreviewed fields from
// the browser. A choice is an index in this exact stored conflict, with zero
// selecting its base. Ordinary value-only requests remain wire compatible.
func (conflict TaskTraceTeamConflict) resolveValue(choice TaskTraceTeamResolution) (string, error) {
	if choice.ItemChoices == nil {
		if choice.Value == conflict.Base {
			return choice.Value, nil
		}
		for _, option := range conflict.Options {
			if choice.Value == option.Value {
				return choice.Value, nil
			}
		}
		return "", errors.New("invalid conflict resolution")
	}
	names, versions := conflict.itemChoices()
	if len(names) == 0 || choice.Value != "" || len(names) != len(choice.ItemChoices) {
		return "", errors.New("invalid outstanding item selections")
	}
	merged := versions[0]
	for _, name := range names {
		index, ok := choice.ItemChoices[name]
		if !ok || index < 0 || index >= len(versions) {
			return "", errors.New("missing or invalid outstanding item selection")
		}
		for part, label := range taskTraceItemChoiceNames {
			if label == name {
				merged.copyField(part, versions[index])
				break
			}
		}
	}
	return merged.render(), nil
}

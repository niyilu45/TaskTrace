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
	"context"
	"errors"
	"fmt"
	"time"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/events"
	"code.vikunja.io/api/pkg/web"

	"xorm.io/xorm"
	"xorm.io/xorm/schemas"
)

var errTaskTraceShareBusy = errors.New("another computer is updating this collaborative task; retry shortly")

// Each pass attempts all ready shares once. Select by share ID because another
// request can move, reimport or remove a binding while waiting for a writer.
type taskTraceSyncPass struct {
	selected  map[string]bool
	waiting   map[string]bool
	transient map[string]int
}

// Queue retries outside the transaction. A genuine access failure on one
// share must not exhaust the retry budget for another or block all shares
// until the full busy-lock deadline.
func (pass *taskTraceSyncPass) deferLock(shareID string, err error) bool {
	if pass == nil || pass.waiting == nil || err == nil {
		return false
	}
	if !errors.Is(err, errTaskTraceShareBusy) {
		if !taskTraceTeamTransientFileError(err) || pass.transient[shareID] >= taskTraceLockRetryLimit {
			return false
		}
		if pass.transient == nil {
			pass.transient = make(map[string]int)
		}
		pass.transient[shareID]++
	}
	pass.waiting[shareID] = true
	return true
}

func (pass *taskTraceSyncPass) acquire(s *xorm.Session, binding *TaskTraceTeamBinding, started bool) (func(), error) {
	wait := taskTraceTeamLockWait
	if pass != nil || (started && s.Engine().Dialect().URI().DBType == schemas.SQLITE) {
		// A caller-supplied transaction may already hold SQLite's only
		// writer. The HTTP path retries after committing and releasing it.
		wait = 0
	}
	release, err := taskTraceTeamAcquireShareLockWithin(binding, wait)
	if pass.deferLock(binding.ShareID, err) {
		return nil, nil
	}
	return release, err
}

// TaskTraceTeamSyncNow serves interactive and background HTTP requests. All
// contended shares share one deadline. Never sleep with a transaction or the
// process-wide team lock held, and never rerun an already successful merge.
func TaskTraceTeamSyncNow(ctx context.Context, a web.Auth, compact bool) (*TaskTraceTeamStatus, error) {
	deadline := time.Now().Add(taskTraceTeamLockWait)
	pass := &taskTraceSyncPass{}
	for delay := 50 * time.Millisecond; ; delay = min(2*delay, 400*time.Millisecond) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if time.Now().Before(deadline) {
			pass.waiting = make(map[string]bool)
		} else {
			// Persist the real per-share error only on the final attempt.
			pass.waiting = nil
		}
		status, err := pass.run(a, compact)
		if err != nil || len(pass.waiting) == 0 {
			return status, err
		}
		pass.selected = pass.waiting
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(min(delay, time.Until(deadline))):
		}
	}
}

func (pass *taskTraceSyncPass) run(a web.Auth, compact bool) (*TaskTraceTeamStatus, error) {
	taskTraceTeamMu.Lock()
	defer taskTraceTeamMu.Unlock()
	s := db.NewSession()
	defer s.Close()
	defer events.CleanupPending(s)
	state, err := taskTraceSyncBindings(s, a, pass)
	if err != nil {
		return nil, err
	}
	if err := s.Commit(); err != nil {
		return nil, fmt.Errorf("save synchronized team tasks: %w", err)
	}
	if len(pass.waiting) != 0 {
		return nil, nil
	}
	return taskTraceSyncStatus(s, a, state, compact)
}

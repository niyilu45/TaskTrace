// SPDX-License-Identifier: AGPL-3.0-or-later
package models

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"code.vikunja.io/api/pkg/web"
	"github.com/google/uuid"
	"xorm.io/xorm"
)

// Read receipts are personal, durable data. Never rewrite the shared notification:
// a read-only collaborator can acknowledge it, and an older peer replaying the
// same notification cannot reset its read state.
func taskTraceTeamNotificationReadPath(binding *TaskTraceTeamBinding, username string) string {
	statePath := taskTraceTeamStatePath()
	if statePath == "" {
		return ""
	}
	key := taskTraceTeamTokenHash(strings.ToLower(username) + "\x00" + binding.ShareID)
	return filepath.Join(filepath.Dir(statePath), "notification-read", key+".json")
}

func taskTraceTeamLoadNotificationReads(binding *TaskTraceTeamBinding, username string) (map[string]bool, error) {
	read := map[string]bool{}
	path := taskTraceTeamNotificationReadPath(binding, username)
	if path == "" {
		return read, errors.New("TaskTrace notification state is unavailable")
	}
	if err := taskTraceTeamReadJSON(path, &read); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if read == nil {
		read = map[string]bool{}
	}
	return read, nil
}

// Serialize inbox actions separately from synchronization. The state and
// manifests below are atomic snapshots; the only writes are to notifications.
var taskTraceTeamNoticeMu sync.Mutex

type taskTraceTeamNoticeSelection map[string]bool

func taskTraceTeamSelectNotifications(ids []string) (taskTraceTeamNoticeSelection, error) {
	selected := taskTraceTeamNoticeSelection{}
	for _, id := range ids {
		parsed, err := uuid.Parse(id)
		if err != nil {
			return nil, errors.New("invalid team notification ID")
		}
		selected[parsed.String()] = true
	}
	return selected, nil
}

// Always match against the visible inbox, including an explicit list from
// an older browser tab. An empty list means all currently visible notices.
func (selected taskTraceTeamNoticeSelection) matches(notice TaskTraceTeamNotification) bool {
	return len(selected) == 0 || selected[notice.ID]
}

func TaskTraceTeamNotificationsRead(s *xorm.Session, a web.Auth, request TaskTraceTeamNotificationsReadRequest) (*TaskTraceTeamStatus, error) {
	taskTraceTeamNoticeMu.Lock()
	defer taskTraceTeamNoticeMu.Unlock()
	selected, err := taskTraceTeamSelectNotifications(request.IDs)
	if err != nil {
		return nil, err
	}
	state, err := taskTraceTeamLoadState()
	if err != nil {
		return nil, err
	}
	status, err := taskTraceTeamStatusLockedFast(s, a, state)
	if err != nil {
		return nil, err
	}
	events := map[string]bool{}
	legacy := map[string][]string{}
	for i := range status.Notifications {
		n := &status.Notifications[i]
		if n.Read || !selected.matches(*n) {
			continue
		}
		n.Read = true
		if taskTraceTeamEventNotice(n.ID) {
			events[n.ID] = true
		} else {
			legacy[n.ShareID] = append(legacy[n.ShareID], n.ID)
		}
	}
	for share, ids := range legacy {
		binding := taskTraceTeamFindBinding(&state, share)
		if binding == nil {
			return nil, errors.New("missing team notification binding")
		}
		read, err := taskTraceTeamLoadNotificationReads(binding, status.Username)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			read[id] = true
		}
		if err := taskTraceTeamWriteJSON(taskTraceTeamNotificationReadPath(binding, status.Username), read); err != nil {
			return nil, err
		}
	}
	if err := taskTraceTeamMarkEventsRead(status.Username, events); err != nil {
		return nil, err
	}
	return &status, nil
}

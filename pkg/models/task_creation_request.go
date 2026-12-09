// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"

	"code.vikunja.io/api/pkg/web"

	"github.com/google/uuid"
	"xorm.io/builder"
	"xorm.io/xorm"
)

// TaskCreationRequest records the committed result of a keyed task creation.
// Keep receipts when tasks are removed so a delayed retry cannot recreate them.
type TaskCreationRequest struct {
	Scope       string `xorm:"varchar(64) not null pk"`
	PayloadHash string `xorm:"varchar(64) not null"`
	TaskID      int64  `xorm:"bigint not null"`
}

func (*TaskCreationRequest) TableName() string { return "task_creation_requests" }

type errTaskCreationRequestConflict struct {
	reason string
}

func (e errTaskCreationRequestConflict) Error() string { return e.reason }

func (e errTaskCreationRequestConflict) HTTPError() web.HTTPError {
	return web.HTTPError{HTTPCode: http.StatusConflict, Code: 4096, Message: e.reason}
}

// SetTaskCreationKey opts this request into durable retries. The body is
// hashed after format conversion and only the result ID is stored.
func (t *Task) SetTaskCreationKey(key uuid.UUID, a web.Auth) error {
	payload, err := json.Marshal(t)
	if err != nil {
		return err
	}
	scope := sha256.Sum256(fmt.Appendf(nil, "%T/%d/%d/%d/%s", a, a.GetID(), t.ProjectID, t.ParentTaskID, key))
	digest := sha256.Sum256(payload)
	t.creationRequest = &TaskCreationRequest{
		Scope:       hex.EncodeToString(scope[:]),
		PayloadHash: hex.EncodeToString(digest[:]),
	}
	return nil
}

// Lock before any snapshot reads. SQLite has already reserved the writer in
// DoCreate, and a row lock serializes the same actor on MySQL/PostgreSQL.
func (t *Task) lockCreationRequest(s *xorm.Session, a web.Auth) error {
	if t.creationRequest == nil || t.creationRequestChecked {
		return nil
	}
	if link, ok := a.(*LinkSharing); ok {
		exists, err := lockingSession(s).ID(link.ID).Get(&LinkSharing{})
		if err != nil {
			return err
		}
		if !exists {
			return ErrGenericForbidden{}
		}
		return nil
	}
	return lockTaskTraceUndoUser(s, a)
}

func (t *Task) checkCreationRequest(s *xorm.Session, a web.Auth) (bool, error) {
	if t.creationRequest == nil || t.creationRequestChecked {
		return true, nil
	}
	var receipt TaskCreationRequest
	exists, err := s.ID(t.creationRequest.Scope).Get(&receipt)
	if err != nil {
		return false, err
	}
	if !exists {
		t.creationRequestChecked = true
		return true, nil
	}
	if receipt.PayloadHash != t.creationRequest.PayloadHash {
		return false, errTaskCreationRequestConflict{reason: "This task creation key was already used with different content."}
	}

	var child Task
	exists, err = s.ID(receipt.TaskID).Get(&child)
	if err != nil {
		return false, err
	}
	if !exists || child.TaskTraceHiddenBy != 0 || child.ProjectID != t.ProjectID {
		return false, errTaskCreationRequestConflict{reason: "The task created by this request was moved or deleted."}
	}
	if t.ParentTaskID != 0 {
		stillLinked, err := s.Where(builder.Eq{
			"task_id": t.ParentTaskID, "other_task_id": child.ID, "relation_kind": RelationKindSubtask,
		}).Exist(&TaskRelation{})
		if err != nil {
			return false, err
		}
		if !stillLinked {
			return false, errTaskCreationRequestConflict{reason: "The task created by this request was moved or deleted."}
		}
	}
	if allowed, err := child.CanWrite(s, a); err != nil || !allowed {
		return allowed, err
	}

	t.creationRequest.TaskID = child.ID
	t.creationRequestChecked = true
	return true, nil
}

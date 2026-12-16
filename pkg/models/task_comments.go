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
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/events"
	"code.vikunja.io/api/pkg/user"
	"code.vikunja.io/api/pkg/web"

	"golang.org/x/net/html"
	"xorm.io/builder"
	"xorm.io/xorm"
	"xorm.io/xorm/schemas"
)

// TaskComment represents a task comment
type TaskComment struct {
	ProgressArchived bool       `xorm:"-" json:"progress_archived,omitempty" readOnly:"true" doc:"A superseded daily revision retained in comment history after deletion of its successor."`
	ID               int64      `xorm:"autoincr pk unique not null" json:"id" param:"commentid" readOnly:"true" doc:"The unique, numeric id of this comment."`
	Comment          string     `xorm:"text not null" json:"comment" valid:"dbtext,required" doc:"The comment text. May contain HTML; mentions are parsed and notify the mentioned users."`
	AuthorID         int64      `xorm:"not null" json:"-"`
	Author           *user.User `xorm:"-" json:"author" readOnly:"true" doc:"The user who wrote the comment. Set from the authenticated user on create; ignored on write."`
	TaskID           int64      `xorm:"index not null" json:"-" param:"task"`

	Reactions ReactionMap `xorm:"-" json:"reactions" readOnly:"true" doc:"The reactions on this comment, keyed by reaction value. Managed through the reactions endpoints, not by writing here."`

	OrderBy string `xorm:"-" json:"-" query:"order_by"`

	// Optional digest of the unmodified HTML read before an edit or delete.
	ExpectedCommentSHA256 string `xorm:"-" json:"-"`

	// Set only by the request permission check, never by collaboration replay.
	recordOutstandingActivity bool
	creationReplayed          bool

	Created time.Time `xorm:"created" json:"created" readOnly:"true" doc:"A timestamp when this comment was created. You cannot change this value."`
	Updated time.Time `xorm:"updated" json:"updated" readOnly:"true" doc:"A timestamp when this comment was last updated. You cannot change this value."`

	web.CRUDable    `xorm:"-" json:"-"`
	web.Permissions `xorm:"-" json:"-"`
}

// TableName holds the table name for the task comments table
func (tc *TaskComment) TableName() string {
	return "task_comments"
}

type errTaskTraceCommentConflict struct {
	outstanding bool
}

func (e errTaskTraceCommentConflict) Error() string {
	if e.outstanding {
		return "The outstanding list changed. Reload it and merge your changes."
	}
	return "A different version of this progress entry has been saved. Reload the entry before retrying."
}

func (e errTaskTraceCommentConflict) HTTPError() web.HTTPError {
	code := 4098
	if e.outstanding {
		code = 4097
	}
	return web.HTTPError{HTTPCode: http.StatusConflict, Code: code, Message: e.Error()}
}

func (tc *TaskComment) matchesCommentDigest(saved string) bool {
	digest := sha256.Sum256([]byte(saved))
	return strings.EqualFold(tc.ExpectedCommentSHA256, hex.EncodeToString(digest[:]))
}

func (tc *TaskComment) checkCommentVersion(s *xorm.Session, saved string, replay bool) error {
	if tc.ExpectedCommentSHA256 == "" {
		return nil
	}
	outstanding := taskTraceTeamIsOutstanding(saved)
	if outstanding {
		// An older empty list can still have the expected digest after a
		// different window appended the first populated list. Editing that
		// old row would succeed without changing anything the user sees.
		var newer []TaskComment
		if err := lockingSession(s).Cols("comment").
			Where("task_id = ? AND id > ? AND (comment LIKE ? OR comment LIKE ? OR comment LIKE ?)",
				tc.TaskID, tc.ID, "%"+taskTraceOutstandingTypeAttribute+"%", "%"+taskTraceOutstandingHeading+"%", "%data-tasktrace-outstanding-note%").
			Find(&newer); err != nil {
			return err
		}
		for _, row := range newer {
			if taskTraceTeamIsOutstanding(row.Comment) {
				return errTaskTraceCommentConflict{outstanding: true}
			}
		}
	}
	if replay || tc.matchesCommentDigest(saved) {
		return nil
	}
	return errTaskTraceCommentConflict{outstanding: outstanding}
}

// Some older editors retained the source marker in the HTML and then appended
// the new revision marker after the references. Keep its complete JSON (which
// may include a separate editor) and leave ordinary comments/imports alone.
func normalizeDailyProgressMarker(body string) string {
	if strings.Count(body, "<!--tasktrace-team:") < 2 {
		return body
	}
	last := strings.LastIndex(body, "<!--tasktrace-team:")
	suffix := strings.TrimSpace(body[last:])
	if match := taskTraceTeamMarker.FindString(suffix); match != suffix {
		return body
	}
	if _, ok := taskTraceTeamReadMarker(suffix); !ok {
		return body
	}
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return body
	}
	heading := taskTraceFirstHeading(doc)
	if heading == nil || !taskTraceDailyHeading.MatchString(strings.TrimSpace(taskTraceText(heading))) {
		return body
	}
	return taskTraceTeamMarker.ReplaceAllString(body[:last], "") + body[last:]
}

// Re-reading history can add ancestry metadata to the same revision between
// retries. Preserve text, whitespace, references and attachment identities.
func taskTraceProgressReplayContent(body string) string {
	body = taskTraceTeamCommentContent(body)
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return body
	}
	heading := taskTraceFirstHeading(doc)
	if heading == nil || !taskTraceDailyHeading.MatchString(strings.TrimSpace(taskTraceText(heading))) {
		return body
	}
	attrs := heading.Attr[:0]
	for _, attr := range heading.Attr {
		if attr.Key != "data-tasktrace-merged" && attr.Key != "data-tasktrace-team-merged" {
			attrs = append(attrs, attr)
		}
	}
	heading.Attr = attrs
	taskTraceWalk(doc, func(n *html.Node) {
		for i, attr := range n.Attr {
			if (attr.Key == "src" || attr.Key == "data-src" || attr.Key == "href") && taskTraceAttachmentPath.MatchString(attr.Val) {
				n.Attr[i].Val = strings.Replace(attr.Val, "/api/v1/", "/api/v2/", 1)
			}
		}
	})
	return taskTraceInnerHTML(doc)
}

// Create creates a new task comment
// @Summary Create a new task comment
// @Description Create a new task comment. The user doing this need to have at least write access to the task this comment should belong to.
// @tags task
// @Accept json
// @Produce json
// @Security JWTKeyAuth
// @Param relation body models.TaskComment true "The task comment object"
// @Param taskID path int true "Task ID"
// @Success 201 {object} models.TaskComment "The created task comment object."
// @Failure 400 {object} web.HTTPError "Invalid task comment object provided."
// @Failure 500 {object} models.Message "Internal error"
// @Router /tasks/{taskID}/comments [put]
func (tc *TaskComment) Create(s *xorm.Session, a web.Auth) (err error) {

	tc.ID = 0
	tc.Created = time.Time{}
	tc.Updated = time.Time{}
	tc.creationReplayed = false
	if tc.recordOutstandingActivity {
		tc.Comment = normalizeDailyProgressMarker(tc.Comment)
	}

	return tc.CreateWithTimestamps(s, a)
}

func (tc *TaskComment) CreateWithTimestamps(s *xorm.Session, a web.Auth) (err error) {
	// Check if the task exists
	task, err := GetTaskByIDSimple(s, tc.TaskID)
	if err != nil {
		return err
	}

	tc.Author, err = GetUserOrLinkShareUser(s, a)
	if err != nil {
		return err
	}
	tc.AuthorID = tc.Author.ID

	// Daily progress writes carry a stable TaskTrace marker. Reusing that
	// marker makes a retry safe when the first request committed but its HTTP
	// response was lost. Without this check the retry would create another
	// comment and another audit/activity event for the same save operation.
	marker, marked := taskTraceTeamReadMarker(tc.Comment)
	outstanding := strings.Contains(tc.Comment, taskTraceOutstandingTypeAttribute) && taskTraceTeamIsOutstanding(tc.Comment)
	var outstandingBefore []taskTraceOutstandingItem
	if marked || outstanding {
		// SQLite already reserves a writer before permissions. On a row-locking
		// database lock the parent too, including when it has no comments yet.
		if tc.recordOutstandingActivity && db.Type() != schemas.SQLITE {
			if _, err := GetTaskSimple(lockingSession(s), &Task{ID: tc.TaskID}); err != nil {
				return err
			}
		}
		var existing []*TaskComment
		if err = lockingSession(s).Where("task_id = ?", tc.TaskID).Desc("id").Find(&existing); err != nil {
			return err
		}
		if tc.recordOutstandingActivity && outstanding {
			// A second editor may have observed an empty list before the first
			// save committed. Never create a newer list hiding the first one, or
			// acknowledge a match with a stale historical copy.
			list, readErr := taskTraceParseOutstanding(existing)
			if readErr != nil {
				return readErr
			}
			if list.comment != nil {
				switch {
				case list.original == tc.Comment:
					existing = []*TaskComment{list.comment}
				case len(list.items) > 0:
					return errTaskTraceCommentConflict{outstanding: true}
				default:
					// Older versions left empty, hidden lists. A first actual
					// addition may replace them, never replay a historical row.
					existing = nil
				}
			}
			outstandingBefore = list.items
		}
		for _, candidate := range existing {
			candidateMarker, candidateMarked := taskTraceTeamReadMarker(candidate.Comment)
			sameMarkedWrite := marked && candidateMarked && candidateMarker.ID == marker.ID
			sameOutstandingWrite := outstanding && candidate.Comment == tc.Comment
			if !sameMarkedWrite && !sameOutstandingWrite {
				continue
			}
			if tc.recordOutstandingActivity && sameMarkedWrite && candidate.Comment != tc.Comment &&
				(!taskTraceTeamMembersEqual(marker.Author, candidateMarker.Author) ||
					taskTraceProgressReplayContent(candidate.Comment) != taskTraceProgressReplayContent(tc.Comment)) {
				return errTaskTraceCommentConflict{}
			}
			if tc.recordOutstandingActivity && sameMarkedWrite && !outstanding {
				// A delayed retry is no longer a receipt for a successful save
				// if this version survives only in deleted progress history.
				if err := taskTraceMarkArchivedProgress(s, []*TaskComment{candidate}); err != nil {
					return err
				}
				if candidate.ProgressArchived {
					return errTaskTraceCommentConflict{}
				}
			}
			candidate.Author = tc.Author
			*tc = *candidate
			tc.creationReplayed = true
			return nil
		}
		if tc.recordOutstandingActivity && marked && !outstanding {
			// A live row restored by Undo must still satisfy an idempotent retry above.
			if err := taskTraceCheckProgressReplay(s, tc.TaskID, marker.ID); err != nil {
				return err
			}
			if tc.ExpectedCommentSHA256 != "" {
				if err := tc.checkDailyProgressBase(s, marker.Author, existing); err != nil {
					return err
				}
			}
		}
	}

	if tc.recordOutstandingActivity && !outstanding {
		if err := tc.assignSharedCommentIdentity(s); err != nil {
			return err
		}
	}

	if !tc.Created.IsZero() && !tc.Updated.IsZero() {
		_, err = s.NoAutoTime().Insert(tc)
		if err != nil {
			return
		}
	} else {
		_, err = s.Insert(tc)
		if err != nil {
			return
		}
	}

	if tc.recordOutstandingActivity && outstanding {
		if err := taskTraceRecordOutstandingActivity(s, tc.Author, tc.TaskID, outstandingBefore, tc.Comment); err != nil {
			return err
		}
	}
	events.DispatchOnCommit(s, &TaskCommentCreatedEvent{
		Task:    &task,
		Comment: tc,
		Doer:    tc.Author,
	})
	return nil
}

// Delete removes a task comment
// @Summary Remove a task comment
// @Description Remove a task comment. The user doing this need to have at least write access to the task this comment belongs to.
// @tags task
// @Accept json
// @Produce json
// @Security JWTKeyAuth
// @Param taskID path int true "Task ID"
// @Param commentID path int true "Comment ID"
// @Success 200 {object} models.Message "The task comment was successfully deleted."
// @Failure 400 {object} web.HTTPError "Invalid task comment object provided."
// @Failure 404 {object} web.HTTPError "The task comment was not found."
// @Failure 500 {object} models.Message "Internal error"
// @Router /tasks/{taskID}/comments/{commentID} [delete]
func (tc *TaskComment) Delete(s *xorm.Session, a web.Auth) error {
	err := tc.ReadOne(lockingSession(s), a)
	if err != nil {
		return err
	}
	if err := tc.checkCommentVersion(s, tc.Comment, false); err != nil {
		return err
	}

	if tc.recordOutstandingActivity {
		if err := taskTraceRecordProgressRemoval(s, tc.TaskID, tc.Comment, true); err != nil {
			return err
		}
	}

	deleted, err := s.
		ID(tc.ID).
		NoAutoCondition().
		Delete(tc)
	if deleted == 0 {
		return ErrTaskCommentDoesNotExist{ID: tc.ID}
	}

	if err != nil {
		return err
	}

	doer, err := GetUserOrLinkShareUser(s, a)
	if err != nil {
		return err
	}
	task, err := GetTaskByIDSimple(s, tc.TaskID)
	if err != nil {
		return err
	}

	if tc.recordOutstandingActivity {
		if err := taskTraceRecordOutstandingActivity(s, doer, tc.TaskID, taskTraceOutstandingActivityItems(tc.Comment), ""); err != nil {
			return err
		}
	}
	events.DispatchOnCommit(s, &TaskCommentDeletedEvent{
		Task:    &task,
		Comment: tc,
		Doer:    doer,
	})
	return nil
}

// Update updates a task text by its ID
// @Summary Update an existing task comment
// @Description Update an existing task comment. The user doing this need to have at least write access to the task this comment belongs to.
// @tags task
// @Accept json
// @Produce json
// @Security JWTKeyAuth
// @Param taskID path int true "Task ID"
// @Param commentID path int true "Comment ID"
// @Success 200 {object} models.TaskComment "The updated task comment object."
// @Failure 400 {object} web.HTTPError "Invalid task comment object provided."
// @Failure 404 {object} web.HTTPError "The task comment was not found."
// @Failure 500 {object} models.Message "Internal error"
// @Router /tasks/{taskID}/comments/{commentID} [post]
func (tc *TaskComment) Update(s *xorm.Session, a web.Auth) error {
	saved := &TaskComment{ID: tc.ID, TaskID: tc.TaskID}
	if err := getTaskCommentSimple(lockingSession(s), saved); err != nil {
		return err
	}
	if tc.recordOutstandingActivity {
		tc.Comment = normalizeDailyProgressMarker(tc.Comment)
		if err := tc.preserveSharedCommentIdentity(s, saved); err != nil {
			return err
		}
	}
	if err := tc.checkCommentVersion(s, saved.Comment, saved.Comment == tc.Comment); err != nil {
		return err
	}
	if saved.Comment == tc.Comment {
		tc.TaskID = saved.TaskID
		tc.AuthorID = saved.AuthorID
		tc.Created = saved.Created
		tc.Updated = saved.Updated
		return nil
	}

	updated, err := s.
		ID(tc.ID).
		Where("comment <> ?", tc.Comment).
		Cols("comment").
		Update(tc)
	if err != nil {
		return err
	}
	if updated == 0 {
		// A simultaneous retry may have written the same value after the read
		// above. Treat that as success without emitting another edit event.
		current := &TaskComment{ID: tc.ID, TaskID: saved.TaskID}
		if readErr := getTaskCommentSimple(s, current); readErr != nil {
			return readErr
		}
		if current.Comment == tc.Comment {
			tc.TaskID = current.TaskID
			tc.AuthorID = current.AuthorID
			tc.Created = current.Created
			tc.Updated = current.Updated
			return nil
		}
		return ErrTaskCommentDoesNotExist{ID: tc.ID, TaskID: saved.TaskID}
	}

	// TaskID is optional here: only routes carrying it in the URL bind it, so fall back to the stored row.
	if tc.TaskID == 0 {
		tc.TaskID = saved.TaskID
	}

	task, err := GetTaskByIDSimple(s, tc.TaskID)
	if err != nil {
		return err
	}

	// Resolve the doer from the session, not from tc.Author: the latter is bound
	// from the request body and could be omitted (nil) or spoofed.
	doer, err := GetUserOrLinkShareUser(s, a)
	if err != nil {
		return err
	}

	if tc.recordOutstandingActivity {
		if err := taskTraceRecordOutstandingActivity(s, doer, tc.TaskID, taskTraceOutstandingActivityItems(saved.Comment), tc.Comment); err != nil {
			return err
		}
	}
	events.DispatchOnCommit(s, &TaskCommentUpdatedEvent{
		Task:    &task,
		Comment: tc,
		Doer:    doer,
	})
	return nil
}

func getTaskCommentSimple(s *xorm.Session, tc *TaskComment) error {
	query := s.
		Where("id = ?", tc.ID).
		NoAutoCondition()

	// When TaskID is provided (e.g. from URL parameters), verify the comment
	// belongs to that task to prevent IDOR attacks.
	if tc.TaskID != 0 {
		query = query.And("task_id = ?", tc.TaskID)
	}

	exists, err := query.Get(tc)
	if err != nil {
		return err
	}
	if !exists {
		return ErrTaskCommentDoesNotExist{
			ID:     tc.ID,
			TaskID: tc.TaskID,
		}
	}

	return nil
}

// ReadOne handles getting a single comment
// @Summary Get a task comment
// @Description Get a task comment. The user doing this need to have at least read access to the task this comment belongs to.
// @tags task
// @Accept json
// @Produce json
// @Security JWTKeyAuth
// @Param taskID path int true "Task ID"
// @Param commentID path int true "Comment ID"
// @Success 200 {object} models.TaskComment "The task comment object."
// @Failure 400 {object} web.HTTPError "Invalid task comment object provided."
// @Failure 404 {object} web.HTTPError "The task comment was not found."
// @Failure 500 {object} models.Message "Internal error"
// @Router /tasks/{taskID}/comments/{commentID} [get]
func (tc *TaskComment) ReadOne(s *xorm.Session, _ web.Auth) (err error) {
	err = getTaskCommentSimple(s, tc)
	if err != nil {
		return err
	}

	authors, err := getUsersOrLinkSharesFromIDs(s, []int64{tc.AuthorID})
	if err != nil {
		return err
	}

	tc.Author = authors[tc.AuthorID]
	return taskTraceMarkArchivedProgress(s, []*TaskComment{tc})
}

// ReadAll returns all comments for a task
// @Summary Get all task comments
// @Description Get all task comments. The user doing this need to have at least read access to the task.
// @tags task
// @Accept json
// @Produce json
// @Security JWTKeyAuth
// @Param taskID path int true "Task ID"
// @Param order_by query string false "Sort order. Can be 'asc' for ascending or 'desc' for descending. Defaults to 'asc'."
// @Success 200 {array} models.TaskComment "The array with all task comments"
// @Failure 500 {object} models.Message "Internal error"
// @Router /tasks/{taskID}/comments [get]
func (tc *TaskComment) ReadAll(s *xorm.Session, auth web.Auth, search string, page int, perPage int) (result interface{}, resultCount int, numberOfTotalItems int64, err error) {

	// Check if the user has access to the task
	canRead, _, err := tc.CanRead(s, auth)
	if err != nil {
		return nil, 0, 0, err
	}
	if !canRead {
		return nil, 0, 0, ErrGenericForbidden{}
	}

	return getAllCommentsForTasksWithoutPermissionCheck(s, []int64{tc.TaskID}, search, page, perPage, tc.OrderBy)
}

func addCommentsToTasks(s *xorm.Session, taskIDs []int64, taskMap map[int64]*Task) (err error) {
	// Only fetch the first page of comments when expanding tasks to avoid
	// loading all comments for tasks with many comments.
	comments, _, _, err := getAllCommentsForTasksWithoutPermissionCheck(s, taskIDs, "", 1, 50, "asc")
	if err != nil {
		return err
	}

	for _, comment := range comments {
		if task, exists := taskMap[comment.TaskID]; exists {
			if task.Comments == nil {
				task.Comments = []*TaskComment{}
			}
			task.Comments = append(task.Comments, comment)
		}
	}

	return nil
}

func addCommentCountToTasks(s *xorm.Session, taskIDs []int64, taskMap map[int64]*Task) error {
	if len(taskIDs) == 0 {
		return nil
	}

	zero := int64(0)
	for _, taskID := range taskIDs {
		if task, ok := taskMap[taskID]; ok {
			task.CommentCount = &zero
		}
	}

	type CommentCount struct {
		TaskID int64 `xorm:"task_id"`
		Count  int64 `xorm:"count"`
	}

	counts := []CommentCount{}

	if err := s.
		Select("task_id, COUNT(*) as count").
		Where(builder.In("task_id", taskIDs)).
		GroupBy("task_id").
		Table("task_comments").
		Find(&counts); err != nil {
		return err
	}

	for _, c := range counts {
		if task, ok := taskMap[c.TaskID]; ok {
			task.CommentCount = &c.Count
		}
	}

	return nil
}

func getAllCommentsForTasksWithoutPermissionCheck(s *xorm.Session, taskIDs []int64, search string, page int, perPage int, orderBy string) (result []*TaskComment, resultCount int, numberOfTotalItems int64, err error) {
	// Because we can't extend the type in general, we need to do this here.
	// Not a good solution, but saves performance.
	type TaskCommentWithAuthor struct {
		TaskComment
		AuthorFromDB *user.User `xorm:"extends" json:"-"`
	}

	order := "asc"
	if orderBy == "desc" {
		order = "desc"
	}

	limit, start := getLimitFromPageIndex(page, perPage)
	comments := []*TaskComment{}
	where := []builder.Cond{
		builder.In("task_id", taskIDs),
	}

	if search != "" {
		where = append(where, db.ILIKE("comment", search))
	}
	query := s.
		Where(builder.And(where...)).
		Join("LEFT", "users", "users.id = task_comments.author_id").
		OrderBy("task_comments.created " + order + ", task_comments.id " + order)
	if limit > 0 {
		query = query.Limit(limit, start)
	}
	err = query.Find(&comments)
	if err != nil {
		return
	}
	if err = taskTraceMarkArchivedProgress(s, comments); err != nil {
		return
	}

	var authorIDs []int64
	var commentIDs []int64
	for _, comment := range comments {
		authorIDs = append(authorIDs, comment.AuthorID)
		commentIDs = append(commentIDs, comment.ID)
	}

	authors, err := getUsersOrLinkSharesFromIDs(s, authorIDs)
	if err != nil {
		return
	}

	reactions, err := getReactionsForEntityIDs(s, ReactionKindComment, commentIDs)
	if err != nil {
		return
	}

	for _, comment := range comments {
		comment.Author = authors[comment.AuthorID]
		r, has := reactions[comment.ID]
		if has {
			comment.Reactions = r
		}
	}

	var totalItemsQuery = s.In("task_id", taskIDs)
	if search != "" {
		totalItemsQuery = totalItemsQuery.And("comment like ?", "%"+search+"%")
	}
	numberOfTotalItems, err = totalItemsQuery.Count(&TaskCommentWithAuthor{})
	return comments, len(comments), numberOfTotalItems, err
}

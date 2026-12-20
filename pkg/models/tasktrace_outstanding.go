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

// TaskTrace shared outstanding-item moves use the task's update permission.
package models

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/events"
	"code.vikunja.io/api/pkg/files"
	"code.vikunja.io/api/pkg/log"
	"code.vikunja.io/api/pkg/user"
	"code.vikunja.io/api/pkg/web"
	"golang.org/x/net/html"
	"xorm.io/xorm"
)

const (
	taskTraceOutstandingHeading       = "TaskTrace 遗留事项清单"
	taskTraceOutstandingTypeAttribute = "data-tasktrace-comment-type"
	taskTraceOutstandingType          = "outstanding"
)

// ErrTaskTraceOutstandingMove means a move cannot be applied to the current lists.
type ErrTaskTraceOutstandingMove struct{ Reason string }

func (e ErrTaskTraceOutstandingMove) Error() string { return e.Reason }
func (e ErrTaskTraceOutstandingMove) HTTPError() web.HTTPError {
	return web.HTTPError{HTTPCode: http.StatusConflict, Code: 4092, Message: e.Reason}
}

// TaskTraceOutstandingMove atomically moves one item, keeping all other items intact.
type TaskTraceOutstandingMove struct {
	TaskID          int64  `json:"task_id" readOnly:"true" doc:"Source task, taken from the URL."`
	ItemID          string `json:"item_id" minLength:"1" maxLength:"200" doc:"Stable data-id of the item in the source list."`
	TargetTaskID    int64  `json:"target_task_id" minimum:"1" doc:"Destination task in the same project; may equal the source to reorder."`
	BeforeItemID    string `json:"before_item_id" maxLength:"200" doc:"Insert before this destination item; empty appends. A missing anchor rejects the move."`
	SourceCommentID int64  `json:"source_comment_id" readOnly:"true" doc:"Canonical source list comment after the move."`
	TargetCommentID int64  `json:"target_comment_id" readOnly:"true" doc:"Canonical destination list comment after the move."`
	web.CRUDable    `json:"-" xorm:"-"`
	web.Permissions `json:"-" xorm:"-"`
	ConfirmShare    bool `json:"-" xorm:"-"`
	shares          map[string]bool
	moveScope       string
	undoScope       *string
	source          Task
	target          Task
	createdFiles    []int64
}

func (m *TaskTraceOutstandingMove) CanCreate(s *xorm.Session, a web.Auth) (bool, error) {
	m.SourceCommentID, m.TargetCommentID = 0, 0
	m.source = Task{ID: m.TaskID}
	m.target = Task{ID: m.TargetTaskID}
	for _, task := range []*Task{&m.source, &m.target} {
		var access taskTraceTeamWriteAccess
		can, err := task.canWriteWithAccess(s, a, &access)
		if err != nil || !can {
			return false, err
		}
		if access.readOnly[m.ItemID] {
			return false, errTaskTraceOutstandingReadOnly{}
		}
		if m.TaskID == m.TargetTaskID {
			break
		}
	}
	var err error
	// CanUpdate caches the task rather than populating its receiver.
	m.source, err = GetTaskByIDSimple(s, m.TaskID)
	if err != nil {
		return false, err
	}
	m.target, err = GetTaskByIDSimple(s, m.TargetTaskID)
	if err != nil {
		return false, err
	}
	if m.source.ProjectID != m.target.ProjectID {
		return false, ErrTaskTraceOutstandingMove{"只能在同一个项目内移动遗留事项。"}
	}
	return m.checkMoveScopes(s)
}

type taskTraceOutstandingItem struct{ id, content, metadata string }
type taskTraceOutstandingList struct {
	comment  *TaskComment
	original string
	items    []taskTraceOutstandingItem
}

func taskTraceWalk(n *html.Node, visit func(*html.Node)) {
	visit(n)
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		taskTraceWalk(child, visit)
	}
}
func taskTraceText(n *html.Node) string {
	var out strings.Builder
	taskTraceWalk(n, func(node *html.Node) {
		if node.Type == html.TextNode {
			out.WriteString(node.Data)
		}
	})
	return out.String()
}
func taskTraceInnerHTML(n *html.Node) string {
	var out bytes.Buffer
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		_ = html.Render(&out, child)
	}
	return out.String()
}
func taskTraceAttribute(n *html.Node, key string) string {
	for _, attr := range n.Attr {
		if attr.Key == key {
			return attr.Val
		}
	}
	return ""
}
func taskTraceOutstandingMetadata(n *html.Node) string {
	var out strings.Builder
	for _, attr := range n.Attr {
		if attr.Key == "data-done" || attr.Key == "data-priority" || attr.Key == "data-completed-at" || attr.Key == "data-reminder" || attr.Key == "data-reminder-repeat" || attr.Key == "data-progress" {
			out.WriteString(` ` + attr.Key + `="` + html.EscapeString(attr.Val) + `"`)
		}
	}
	return out.String()
}
// History contains a copy of rich notes. Its headings, lists and even other
// activity labels are quoted content, never the live checklist or a deletion.
// Conversely a copy pasted inside a real row cannot reclassify the entire list.
func taskTraceOutstandingHistoryNode(doc *html.Node) *html.Node {
	for node := range doc.Descendants() {
		if node.Type != html.ElementNode {
			continue
		}
		switch taskTraceAttribute(node, taskTraceOutstandingTypeAttribute) {
		case taskTraceOutstandingActivityType:
			return node
		case taskTraceOutstandingType:
			return nil
		}
		if taskTraceAttribute(node, "data-tasktrace-review-change") == "1" {
			return node
		}
		if node.Data == "h3" || node.Data == "li" {
			return nil
		}
	}
	return nil
}

func taskTraceItemActivityNode(body string) *html.Node {
	if !strings.Contains(body, taskTraceOutstandingActivityType) {
		return nil
	}
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return nil
	}
	node := taskTraceOutstandingHistoryNode(doc)
	if node == nil || taskTraceAttribute(node, taskTraceOutstandingTypeAttribute) != taskTraceOutstandingActivityType {
		return nil
	}
	return node
}

func taskTraceOutstandingNoteNode(node *html.Node) bool {
	return node.Type == html.ElementNode && node.Data == "aside" && slices.ContainsFunc(node.Attr, func(attr html.Attribute) bool {
		return attr.Key == "data-tasktrace-outstanding-note"
	})
}

func taskTraceFirstHeading(doc *html.Node) *html.Node {
	if taskTraceOutstandingHistoryNode(doc) != nil {
		return nil
	}
	for node := range doc.Descendants() {
		if node.Type == html.ElementNode && node.Data == "h3" {
			return node
		}
	}
	return nil
}

func taskTraceOutstandingListNode(heading *html.Node) *html.Node {
	if heading == nil {
		return nil
	}
	for node := heading.NextSibling; node != nil; node = node.NextSibling {
		if node.Type == html.ElementNode {
			if node.Data == "ul" {
				return node
			}
			return nil
		}
	}
	return nil
}

func taskTraceIsOutstandingDocument(doc *html.Node) bool {
	if taskTraceOutstandingHistoryNode(doc) != nil {
		return false
	}
	for node := range doc.Descendants() {
		if node.Type != html.ElementNode {
			continue
		}
		if taskTraceAttribute(node, taskTraceOutstandingTypeAttribute) == taskTraceOutstandingType ||
			(node.Data == "h3" && strings.TrimSpace(taskTraceText(node)) == taskTraceOutstandingHeading) ||
			taskTraceOutstandingNoteNode(node) {
			return true
		}
	}
	return false
}

func taskTraceOutstandingListInDocument(doc, heading *html.Node) *html.Node {
	if list := taskTraceOutstandingListNode(heading); list != nil {
		return list
	}
	var result *html.Node
	taskTraceWalk(doc, func(node *html.Node) {
		if result != nil || node.Type != html.ElementNode || node.Data != "ul" {
			return
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if child.Type == html.ElementNode && child.Data == "li" && taskTraceAttribute(child, "data-id") != "" {
				result = node
				return
			}
		}
	})
	return result
}

var taskTraceDailyHeading = regexp.MustCompile(`^每日进展\s*[·:：]\s*(\d{4}-\d{2}-\d{2})$`)
var taskTraceLineBreak = regexp.MustCompile(`(?i)<br\s*/?>(?:\r?\n)?`)

func taskTraceReadOutstanding(s *xorm.Session, taskID int64) (*taskTraceOutstandingList, error) {
	comments := []*TaskComment{}
	if err := s.Where("task_id = ?", taskID).Desc("id").Find(&comments); err != nil {
		return nil, err
	}
	return taskTraceParseOutstanding(comments)
}
func taskTraceParseOutstanding(comments []*TaskComment) (*taskTraceOutstandingList, error) {
	return taskTraceParseOutstandingRows(comments, true)
}

func taskTraceParseOutstandingRows(comments []*TaskComment, repairIDs bool) (*taskTraceOutstandingList, error) {
	result := &taskTraceOutstandingList{items: []taskTraceOutstandingItem{}}
	type note struct {
		comment      *TaskComment
		doc, heading *html.Node
		date         string
	}
	notes := []note{}
	absorbed := map[int64]bool{}
	// Canonical lists are selected by ID, not timestamps (as in the web helper).
	sort.SliceStable(comments, func(i, j int) bool { return comments[i].ID > comments[j].ID })
	for _, comment := range comments {
		doc, err := html.Parse(strings.NewReader(comment.Comment))
		if err != nil {
			return nil, err
		}
		heading := taskTraceFirstHeading(doc)
		if taskTraceIsOutstandingDocument(doc) {
			result.comment = comment
			result.original = comment.Comment
			list := taskTraceOutstandingListInDocument(doc, heading)
			if list == nil {
				return result, nil
			}
			for _, item := range taskTraceOutstandingRows(list, repairIDs) {
				id := taskTraceAttribute(item, "data-id")
				if id == "" {
					id = fmt.Sprintf("item-%d", len(result.items))
				}
				result.items = append(result.items, taskTraceOutstandingItem{id, taskTraceInnerHTML(item), taskTraceOutstandingMetadata(item)})
			}
			return result, nil
		}
		if heading == nil {
			continue
		}
		for _, idText := range strings.Split(taskTraceAttribute(heading, "data-tasktrace-merged"), ",") {
			id, _ := strconv.ParseInt(idText, 10, 64)
			if id > 0 && id != comment.ID {
				absorbed[id] = true
			}
		}
		match := taskTraceDailyHeading.FindStringSubmatch(strings.TrimSpace(taskTraceText(heading)))
		if len(match) == 0 {
			continue
		}
		date := match[1]
		if _, err := time.Parse("2006-01-02", date); err != nil {
			date = comment.Created.Format("2006-01-02")
		}
		notes = append(notes, note{comment, doc, heading, date})
	}
	sort.SliceStable(notes, func(i, j int) bool {
		if notes[i].date != notes[j].date {
			return notes[i].date > notes[j].date
		}
		if !notes[i].comment.Created.Equal(notes[j].comment.Created) {
			return notes[i].comment.Created.After(notes[j].comment.Created)
		}
		return notes[i].comment.ID > notes[j].comment.ID
	})
	for _, note := range notes {
		if absorbed[note.comment.ID] {
			continue
		}
		outstanding := ""
		found := false
		taskTraceWalk(note.doc, func(n *html.Node) {
			if found || n.Type != html.ElementNode || n.Data != "p" || strings.TrimSpace(taskTraceText(n)) != "遗留问题 / 下一步" {
				return
			}
			strong := false
			taskTraceWalk(n, func(child *html.Node) {
				if child.Type == html.ElementNode && child.Data == "strong" {
					strong = true
				}
			})
			if !strong {
				return
			}
			found = true
			next := n.NextSibling
			for next != nil && next.Type != html.ElementNode {
				next = next.NextSibling
			}
			if next != nil && next.Data == "p" {
				outstanding = taskTraceInnerHTML(next)
			}
		})
		index := 0
		for _, content := range taskTraceLineBreak.Split(outstanding, -1) {
			if strings.TrimSpace(content) == "" {
				continue
			}
			result.items = append(result.items, taskTraceOutstandingItem{fmt.Sprintf("legacy-%d-%d", note.comment.ID, index), content, ""})
			index++
		}
		break // The latest daily note's empty list is authoritative too.
	}
	return result, nil
}

func taskTraceFindItem(items []taskTraceOutstandingItem, id string) int {
	for index, item := range items {
		if item.id == id {
			return index
		}
	}
	return -1
}
func taskTraceValidateItemIDs(items []taskTraceOutstandingItem) error {
	seen := map[string]bool{}
	for _, item := range items {
		if seen[item.id] {
			return ErrTaskTraceOutstandingMove{"遗留事项编号重复，请刷新清单后重试。"}
		}
		seen[item.id] = true
	}
	return nil
}

func (m *TaskTraceOutstandingMove) Create(s *xorm.Session, a web.Auth) error {
	// Row locks serialize moves on either list. SQLite serializes writers itself.
	ids := []int64{m.TaskID, m.TargetTaskID}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for index, id := range ids {
		if index > 0 && ids[index-1] == id {
			continue
		}
		var row Task
		exists, err := lockingSession(s).ID(id).Get(&row)
		if err != nil {
			return err
		}
		if !exists {
			return ErrTaskDoesNotExist{ID: id}
		}
		if row.ProjectID != m.source.ProjectID {
			return ErrTaskTraceOutstandingMove{"任务所属项目已改变，请刷新后重试。"}
		}
	}
	source, err := taskTraceReadOutstanding(s, m.TaskID)
	if err != nil {
		return err
	}
	if err := taskTraceValidateItemIDs(source.items); err != nil {
		return err
	}
	from := taskTraceFindItem(source.items, m.ItemID)
	if from < 0 {
		return ErrTaskTraceOutstandingMove{"遗留事项已改变或已被移动，请刷新后重试。"}
	}
	target := source
	if m.TaskID != m.TargetTaskID {
		target, err = taskTraceReadOutstanding(s, m.TargetTaskID)
		if err != nil {
			return err
		}
		if err := taskTraceValidateItemIDs(target.items); err != nil {
			return err
		}
		if taskTraceFindItem(target.items, m.ItemID) >= 0 {
			return ErrTaskTraceOutstandingMove{"目标任务已有相同编号的遗留事项，请刷新后重试。"}
		}
	}
	if m.BeforeItemID != "" && taskTraceFindItem(target.items, m.BeforeItemID) < 0 {
		return ErrTaskTraceOutstandingMove{"目标位置已改变，请刷新后重新拖动。"}
	}
	if m.TaskID == m.TargetTaskID && m.ItemID == m.BeforeItemID {
		if source.comment != nil {
			m.SourceCommentID = source.comment.ID
			m.TargetCommentID = source.comment.ID
		}
		return nil
	}
	item := source.items[from]
	original := item
	source.items = append(source.items[:from:from], source.items[from+1:]...)
	if m.TaskID != m.TargetTaskID {
		item.content, err = m.copyImages(s, a, item.content)
		if err != nil {
			return err
		}
	}
	insert := len(target.items)
	if m.BeforeItemID != "" {
		insert = taskTraceFindItem(target.items, m.BeforeItemID)
	}
	target.items = append(target.items, taskTraceOutstandingItem{})
	copy(target.items[insert+1:], target.items[insert:])
	target.items[insert] = item
	doer, err := GetUserOrLinkShareUser(s, a)
	if err != nil {
		return err
	}
	m.SourceCommentID, err = taskTraceWriteOutstanding(s, a, doer, m.source, source)
	if err != nil {
		return err
	}
	if m.TaskID == m.TargetTaskID {
		m.TargetCommentID = m.SourceCommentID
		if from == insert || !taskTraceTeamEnabled() {
			return nil
		}
		order := make([]string, len(source.items))
		for i := range source.items {
			order[i] = source.items[i].id
		}
		return taskTraceQueueOrderChange(s, m.TaskID, m.ItemID, order)
	}
	m.TargetCommentID, err = taskTraceWriteOutstanding(s, a, doer, m.target, target)
	if err != nil {
		return err
	}
	// Normal sync also uses taskTraceWriteOutstanding. Only record a user's
	// actual transfer here, with one removal and one addition, in the same
	// transaction as the lists. Reordering has no content changes.
	if err := taskTraceRecordOutstandingActivity(s, doer, m.TaskID, []taskTraceOutstandingItem{original}, ""); err != nil {
		return err
	}
	added := &taskTraceOutstandingList{items: []taskTraceOutstandingItem{item}}
	if err := taskTraceRecordOutstandingActivity(s, doer, m.TargetTaskID, nil, added.render()); err != nil {
		return err
	}
	return m.queueSharedMove(s)
}
func (list *taskTraceOutstandingList) render() string {
	var out strings.Builder
	out.WriteString(`<h3 ` + taskTraceOutstandingTypeAttribute + `="` + taskTraceOutstandingType + `">` + taskTraceOutstandingHeading + "</h3><ul>")
	for _, item := range list.items {
		out.WriteString(`<li data-id="` + html.EscapeString(item.id) + `"` + item.metadata + `>` + item.content + "</li>")
	}
	out.WriteString("</ul>")
	return out.String()
}

func taskTraceWriteOutstanding(s *xorm.Session, a web.Auth, doer *user.User, task Task, list *taskTraceOutstandingList) (int64, error) {
	body := list.render()
	if list.comment == nil {
		comment := &TaskComment{TaskID: task.ID, Comment: body}
		if err := comment.Create(s, a); err != nil {
			return 0, err
		}
		return comment.ID, nil
	}
	if list.original == body {
		return list.comment.ID, nil
	}
	comment := *list.comment
	comment.Comment = body
	count, err := s.Where("id = ? AND task_id = ? AND comment = ?", comment.ID, task.ID, list.original).Cols("comment").Update(&comment)
	if err != nil {
		return 0, err
	}
	if count != 1 {
		return 0, ErrTaskTraceOutstandingMove{"遗留事项清单已被其他操作修改，请刷新后重试。"}
	}
	events.DispatchOnCommit(s, &TaskCommentUpdatedEvent{Task: &task, Comment: &comment, Doer: doer})
	return comment.ID, nil
}

var taskTraceAttachmentPath = regexp.MustCompile(`^/api/v[12]/tasks/([0-9]+)/attachments/([0-9]+)$`)

// Match the retained attachment before any editor-only preview bytes.
func taskTraceMoveImageSource(img *html.Node) string {
	for _, key := range []string{"data-tasktrace-src", "data-src", "src"} {
		if value := strings.TrimSpace(taskTraceAttribute(img, key)); value != "" && value != "#" {
			return value
		}
	}
	return ""
}

func (m *TaskTraceOutstandingMove) copyImages(s *xorm.Session, a web.Auth, content string) (string, error) {
	doc, err := html.Parse(strings.NewReader(content))
	if err != nil {
		return "", err
	}
	images := []*html.Node{}
	var body *html.Node
	taskTraceWalk(doc, func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "img" {
			images = append(images, n)
		}
		if n.Type == html.ElementNode && n.Data == "body" {
			body = n
		}
	})
	copies := map[[2]int64]string{}
	target := map[uint64]map[string]int64{}
	for _, img := range images {
		parsed, err := url.Parse(taskTraceMoveImageSource(img))
		// Only TaskTrace relative attachment references are handled. Never fetch remote URLs.
		if err != nil || parsed.IsAbs() || parsed.Host != "" {
			continue
		}
		match := taskTraceAttachmentPath.FindStringSubmatch(parsed.Path)
		if len(match) == 0 {
			continue
		}
		ownerID, ownerErr := strconv.ParseInt(match[1], 10, 64)
		attachmentID, idErr := strconv.ParseInt(match[2], 10, 64)
		if ownerErr != nil || idErr != nil || ownerID <= 0 || attachmentID <= 0 {
			return "", ErrTaskAttachmentDoesNotExist{TaskID: ownerID, AttachmentID: attachmentID}
		}
		key := [2]int64{ownerID, attachmentID}
		replacement, exists := copies[key]
		if !exists {
			replacement, err = m.copyAttachment(s, a, ownerID, attachmentID, target)
			if err != nil {
				return "", err
			}
			copies[key] = replacement
		}
		// Persist a single URL understood by both clients, without temporary
		// blob previews or a TipTap element ID pointing to the former task.
		attrs := img.Attr[:0]
		for _, attr := range img.Attr {
			switch attr.Key {
			case "data-tasktrace-src", "data-src", "src":
				continue
			case "id":
				if strings.HasPrefix(attr.Val, "tiptap-image-") {
					continue
				}
			}
			attrs = append(attrs, attr)
		}
		attrs = append(attrs, html.Attribute{Key: "src", Val: replacement})
		img.Attr = attrs
	}
	if body == nil {
		return content, nil
	}
	return taskTraceInnerHTML(body), nil
}

// Load one size bucket per move. The sync binding's digest cache can point
// to deleted or restricted attachments, so verify visibility and bytes now.
func (m *TaskTraceOutstandingMove) targetImages(s *xorm.Session, a web.Auth, size uint64) (map[string]int64, error) {
	can, _, err := (&TaskAttachment{TaskID: m.TargetTaskID}).CanRead(s, a)
	if err != nil {
		return nil, err
	}
	if !can {
		return nil, ErrGenericForbidden{}
	}
	var candidates []TaskAttachment
	err = s.Table("task_attachments").Alias("ta").
		Select("ta.id, ta.file_id").
		Join("INNER", []string{"files", "f"}, "f.id = ta.file_id").
		Where("ta.task_id = ? AND ta.task_trace_restricted = ? AND f.size = ?", m.TargetTaskID, false, size).
		Asc("ta.id").Find(&candidates)
	if err != nil {
		return nil, err
	}
	matches := make(map[string]int64)
	for _, candidate := range candidates {
		file := &files.File{ID: candidate.FileID}
		if err := file.LoadFileByID(); err != nil {
			if files.IsErrFileDoesNotExist(err) {
				continue
			}
			return nil, err
		}
		digest, actual, err := taskTraceTeamCopyAttachment(io.Discard, file.File)
		_ = file.File.Close()
		if err != nil {
			return nil, err
		}
		if actual == size && matches[digest] == 0 {
			matches[digest] = candidate.ID
		}
	}
	return matches, nil
}

func (m *TaskTraceOutstandingMove) copyAttachment(s *xorm.Session, a web.Auth, ownerID, attachmentID int64, target map[uint64]map[string]int64) (string, error) {
	attachment := &TaskAttachment{ID: attachmentID, TaskID: ownerID}
	can, _, err := attachment.CanRead(s, a)
	if err != nil {
		return "", err
	}
	if !can {
		return "", ErrGenericForbidden{}
	}
	if err = attachment.ReadOne(s, a); err != nil {
		return "", err
	}
	if err = attachment.File.LoadFileByID(); err != nil {
		return "", err
	}
	defer attachment.File.File.Close()
	if ownerID == m.TargetTaskID {
		return fmt.Sprintf("/api/v1/tasks/%d/attachments/%d", ownerID, attachmentID), nil
	}
	temp, err := os.CreateTemp("", "tasktrace-move-image-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	digest, size, err := taskTraceTeamCopyAttachment(temp, attachment.File.File)
	if err != nil {
		return "", err
	}
	if target[size] == nil {
		target[size], err = m.targetImages(s, a, size)
		if err != nil {
			return "", err
		}
	}
	if id := target[size][digest]; id != 0 {
		return fmt.Sprintf("/api/v1/tasks/%d/attachments/%d", m.TargetTaskID, id), nil
	}
	if _, err = temp.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	newFile, err := files.CreateWithMimeAndSession(s, temp, attachment.File.Name, attachment.File.Size, a, attachment.File.Mime, true)
	if newFile != nil && newFile.ID > 0 {
		m.createdFiles = append(m.createdFiles, newFile.ID)
	}
	if err != nil {
		return "", err
	}
	doer, err := GetUserOrLinkShareUser(s, a)
	if err != nil {
		return "", err
	}
	copied := &TaskAttachment{TaskID: m.TargetTaskID, FileID: newFile.ID, File: newFile, CreatedByID: doer.ID, CreatedBy: doer}
	if _, err = s.Insert(copied); err != nil {
		return "", err
	}
	target[size][digest] = copied.ID
	events.DispatchOnCommit(s, &TaskAttachmentCreatedEvent{Task: &m.target, Attachment: copied, Doer: doer})
	return fmt.Sprintf("/api/v1/tasks/%d/attachments/%d", m.TargetTaskID, copied.ID), nil
}

// CleanupCreatedFiles must be called after a failed transaction, never after commit.
func (m *TaskTraceOutstandingMove) CleanupCreatedFiles() {
	if len(m.createdFiles) == 0 {
		return
	}

	// SQLite can reuse a rolled-back ID immediately. Keep the writer reserved
	// from the first row check through blob removal so an upload cannot claim
	// the same ID between them. Closing rolls back the empty reservation.
	s := db.NewSession()
	defer s.Close()
	if err := db.ReserveWrite(s); err != nil {
		log.Errorf("Could not reserve TaskTrace move image cleanup: %s", err)
		return
	}
	for _, id := range m.createdFiles {
		exists, err := s.ID(id).Exist(&files.File{})
		if err != nil {
			log.Errorf("Could not check TaskTrace move image %d: %s", id, err)
			return
		}
		if exists {
			continue
		}
		if err := files.DeleteBlob(id); err != nil {
			log.Errorf("Could not clean up TaskTrace move image %d: %s", id, err)
		}
	}
	m.createdFiles = nil
}

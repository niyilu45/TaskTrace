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
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"code.vikunja.io/api/pkg/db"

	"golang.org/x/net/html"
)

// The hourly cleaner scans drafts before taking the SQLite writer. A successful
// image draft invalidates that scan, without re-reading all drafts under lock.
var taskTraceDraftImageVersion atomic.Uint64
var ErrTaskTraceDraftAttachmentMissing = errors.New("draft attachment is no longer available")

// Only live editor fields refer to required images. The original version in
// source/base is retained for offline conflict detection and may be obsolete.
func taskTraceDraftImageLinks(content string) map[int64]int64 {
	if !strings.Contains(content, "attachments") && !strings.Contains(content, "attachmentId") {
		return nil
	}
	var draft struct {
		Progress string
		Note     string
		HTML     string
		Images   []struct {
			Source       string
			AttachmentID int64
		}
	}
	if err := json.Unmarshal([]byte(content), &draft); err != nil {
		// Legacy, unstructured draft files can contain plain HTML.
		draft.HTML = content
	}
	links := map[int64]int64{}
	add := func(source string) {
		if !strings.Contains(source, "attachments") {
			return
		}
		u, err := url.Parse(strings.TrimSpace(source))
		if err != nil || (u.Host != "" && u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" && u.Hostname() != "::1") {
			return
		}
		match := taskTraceAttachmentPath.FindStringSubmatch(u.Path)
		if len(match) == 0 {
			return
		}
		owner, _ := strconv.ParseInt(match[1], 10, 64)
		id, _ := strconv.ParseInt(match[2], 10, 64)
		links[id] = owner
	}
	for _, image := range draft.Images {
		if image.Source != "" {
			add(image.Source)
		} else if image.AttachmentID > 0 {
			links[image.AttachmentID] = 0 // Older drafts stored only the local attachment ID.
		}
	}
	for _, body := range []string{draft.Progress, draft.Note, draft.HTML} {
		if !strings.Contains(body, "attachments") {
			continue
		}
		scan := html.NewTokenizer(strings.NewReader(body))
		for token := scan.Next(); token != html.ErrorToken; token = scan.Next() {
			if token != html.StartTagToken && token != html.SelfClosingTagToken {
				continue
			}
			node := scan.Token()
			switch node.Data {
			case "img":
				add(taskTraceMoveImageSource(&html.Node{Attr: node.Attr}))
			case "a":
				add(taskTraceAttribute(&html.Node{Attr: node.Attr}, "href"))
			}
		}
	}
	return links
}

// TaskTracePublishDraft serializes the final local rename with undo and image
// cleanup. The caller has already written and closed the temporary file.
func TaskTracePublishDraft(content string, publish func() error) error {
	links := taskTraceDraftImageLinks(content)
	if len(links) == 0 {
		return publish()
	}
	s := db.NewReadSession()
	defer s.Close()
	if err := s.Begin(); err != nil {
		return err
	}
	// Closing the session releases the write reservation. There are no DB changes.
	if err := db.ReserveWrite(s); err != nil {
		return err
	}
	ids := make([]int64, 0, len(links))
	for id := range links {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for batch := range slices.Chunk(ids, 400) {
		var rows []TaskAttachment
		err := lockingSession(s).Table("task_attachments").Alias("ta").
			Select("ta.id, ta.task_id").
			Join("INNER", []string{"files", "f"}, "f.id = ta.file_id").
			Where("ta.task_trace_restricted = ?", false).
			In("ta.id", batch).Find(&rows)
		if err != nil {
			return err
		}
		if len(rows) != len(batch) {
			return ErrTaskTraceDraftAttachmentMissing
		}
		for _, row := range rows {
			if owner := links[row.ID]; owner != 0 && owner != row.TaskID {
				return ErrTaskTraceDraftAttachmentMissing
			}
		}
	}
	if err := publish(); err != nil {
		return err
	}
	taskTraceDraftImageVersion.Add(1)
	return nil
}

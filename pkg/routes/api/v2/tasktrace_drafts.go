// SPDX-License-Identifier: AGPL-3.0-or-later
package apiv2

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"code.vikunja.io/api/pkg/config"
	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/utils"

	"github.com/danielgtaylor/huma/v2"
)

const taskTraceDraftLimit = 64 << 20

var taskTraceDraftKey = regexp.MustCompile(`^[A-Za-z0-9._-]{1,120}$`)
var taskTraceDraftMu sync.Mutex

type taskTraceDraftState struct {
	Exists  bool      `json:"exists"`
	Content string    `json:"content,omitempty"`
	Updated time.Time `json:"updated,omitempty"`
}

func taskTraceDraftRecover(path string) error {
	backup := path + ".bak"
	if _, err := os.Stat(path); err == nil {
		_ = os.Remove(backup)
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(backup, path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func taskTraceDraftReplace(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := taskTraceDraftRecover(path); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err = tmp.Chmod(0o600); err == nil {
		var written int
		written, err = tmp.WriteString(content)
		if err == nil && written != len(content) {
			err = io.ErrShortWrite
		}
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return models.TaskTracePublishDraft(content, func() error {
		return taskTraceDraftRename(path, tmpPath)
	})
}

func taskTraceDraftRename(path, tmpPath string) error {
	var err error
	backup := path + ".bak"
	_ = os.Remove(backup)
	oldExists := false
	if _, statErr := os.Stat(path); statErr == nil {
		oldExists = true
		if err = os.Rename(path, backup); err != nil {
			return err
		}
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	if err = os.Rename(tmpPath, path); err != nil {
		if oldExists {
			_ = os.Rename(backup, path)
		}
		return err
	}
	_ = os.Remove(backup)
	return nil
}

func init() { AddRouteRegistrar(RegisterTaskTraceDraftRoutes) }

func RegisterTaskTraceDraftRoutes(api huma.API) {
	tags := []string{"tasktrace-drafts"}
	Register(api, huma.Operation{OperationID: "tasktrace-draft-read", Summary: "Read a local TaskTrace draft", Method: http.MethodGet, Path: "/tasktrace/drafts/{kind}/{task}/{key}", Tags: tags}, taskTraceDraftRead)
	Register(api, huma.Operation{
		OperationID: "tasktrace-draft-write",
		Summary:     "Cache a local TaskTrace draft",
		Description: "Writes an uncommitted editor draft under the local .cache folder. It does not modify the task or its progress.",
		Method:      http.MethodPut,
		Path:        "/tasktrace/drafts/{kind}/{task}/{key}",
		Tags:        tags,
		// The browser sends an escaped JSON string inside a JSON object.
		MaxBodyBytes: 2*taskTraceDraftLimit + 1024,
	}, taskTraceDraftWrite)
	Register(api, huma.Operation{OperationID: "tasktrace-draft-delete", Summary: "Delete a local TaskTrace draft", Method: http.MethodDelete, Path: "/tasktrace/drafts/{kind}/{task}/{key}", Tags: tags}, taskTraceDraftDelete)
}

func taskTraceDraftPath(ctx context.Context, kind string, taskID int64, key string) (string, error) {
	if kind != "progress" && kind != "outstanding" {
		return "", errors.New("unsupported draft kind")
	}
	if taskID <= 0 || !taskTraceDraftKey.MatchString(key) {
		return "", errors.New("invalid draft key")
	}
	a, err := authFromCtx(ctx)
	if err != nil {
		return "", err
	}
	s := db.NewReadSession()
	defer s.Close()
	can, err := (&models.Task{ID: taskID}).CanUpdate(s, a)
	if err != nil {
		return "", err
	}
	if !can {
		return "", models.ErrGenericForbidden{}
	}
	cacheRoot := filepath.Clean(config.ServiceRootpath.GetString())
	if strings.EqualFold(filepath.Base(cacheRoot), "data") {
		cacheRoot = filepath.Dir(cacheRoot)
	}
	return filepath.Join(cacheRoot, ".cache", "tasktrace-drafts", strconv.FormatInt(a.GetID(), 10), kind, strconv.FormatInt(taskID, 10), key+".json"), nil
}

func taskTraceDraftRead(ctx context.Context, in *struct {
	Kind   string `path:"kind"`
	TaskID int64  `path:"task"`
	Key    string `path:"key"`
}) (*singleReadBody[taskTraceDraftState], error) {
	path, err := taskTraceDraftPath(ctx, in.Kind, in.TaskID, in.Key)
	if err != nil {
		return nil, translateDomainError(err)
	}
	taskTraceDraftMu.Lock()
	defer taskTraceDraftMu.Unlock()
	if err = taskTraceDraftRecover(path); err != nil {
		return nil, huma.Error500InternalServerError("recover cached draft", err)
	}
	content, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return &singleReadBody[taskTraceDraftState]{Body: &taskTraceDraftState{}}, nil
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("read cached draft", err)
	}
	info, _ := os.Stat(path)
	state := taskTraceDraftState{Exists: true, Content: string(content)}
	if info != nil {
		state.Updated = info.ModTime()
	}
	return &singleReadBody[taskTraceDraftState]{
		ETag: fmt.Sprintf(`"%x"`, sha256.Sum256(content)),
		Body: &state,
	}, nil
}

// Check under taskTraceDraftMu, including recovery of an interrupted rename.
// Older clients send neither header and still use the original JSON files.
func taskTraceDraftPrecondition(path, match, noneMatch, proposed string) error {
	if match == "" && noneMatch == "" {
		return nil
	}
	if err := taskTraceDraftRecover(path); err != nil {
		return huma.Error500InternalServerError("recover cached draft", err)
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		if match == "" || proposed == "" {
			return nil
		}
		return huma.Error412PreconditionFailed("draft removed in another editor")
	}
	if err != nil {
		return huma.Error500InternalServerError("read cached draft", err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return huma.Error500InternalServerError("check cached draft", err)
	}
	tag := fmt.Sprintf(`"%x"`, hash.Sum(nil))
	// A PUT retry after a lost response may already be on disk.
	if tag != proposed && (tag != match || noneMatch == "*") {
		return huma.Error412PreconditionFailed("draft changed in another editor")
	}
	return nil
}

func taskTraceDraftWrite(ctx context.Context, in *struct {
	Kind        string `path:"kind"`
	TaskID      int64  `path:"task"`
	Key         string `path:"key"`
	IfMatch     string `header:"If-Match" hidden:"true"`
	IfNoneMatch string `header:"If-None-Match" hidden:"true" pattern:"^[*]$"`
	Body        struct {
		Content string `json:"content"`
	}
}) (*singleReadBody[taskTraceDraftState], error) {
	path, err := taskTraceDraftPath(ctx, in.Kind, in.TaskID, in.Key)
	if err != nil {
		return nil, translateDomainError(err)
	}
	if len(in.Body.Content) > taskTraceDraftLimit {
		return nil, huma.Error422UnprocessableEntity("cached draft is too large", fmt.Errorf("draft exceeds %d bytes", taskTraceDraftLimit))
	}
	tag := `"` + utils.Sha256Hex(in.Body.Content) + `"`
	taskTraceDraftMu.Lock()
	defer taskTraceDraftMu.Unlock()
	if err := taskTraceDraftPrecondition(path, in.IfMatch, in.IfNoneMatch, tag); err != nil {
		return nil, err
	}
	if err := taskTraceDraftReplace(path, in.Body.Content); err != nil {
		if errors.Is(err, models.ErrTaskTraceDraftAttachmentMissing) {
			return nil, huma.Error409Conflict("草稿中的附件已失效，请重新添加后再保存。") //nolint:gosmopolitan // Shown to desktop users.
		}
		return nil, huma.Error500InternalServerError("replace cached draft", err)
	}
	state := taskTraceDraftState{
		Exists:  true,
		Updated: time.Now(),
	}
	if in.IfMatch == "" && in.IfNoneMatch == "" {
		state.Content = in.Body.Content
	}
	return &singleReadBody[taskTraceDraftState]{
		ETag: tag,
		Body: &state,
	}, nil
}

func taskTraceDraftDelete(ctx context.Context, in *struct {
	Kind        string `path:"kind"`
	TaskID      int64  `path:"task"`
	Key         string `path:"key"`
	IfMatch     string `header:"If-Match" hidden:"true"`
	IfNoneMatch string `header:"If-None-Match" hidden:"true" pattern:"^[*]$"`
}) (*singleBody[taskTraceDraftState], error) {
	path, err := taskTraceDraftPath(ctx, in.Kind, in.TaskID, in.Key)
	if err != nil {
		return nil, translateDomainError(err)
	}
	taskTraceDraftMu.Lock()
	defer taskTraceDraftMu.Unlock()
	if err := taskTraceDraftPrecondition(path, in.IfMatch, in.IfNoneMatch, ""); err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return nil, huma.Error500InternalServerError("delete cached draft", err)
	}
	_ = os.Remove(path + ".bak")
	return &singleBody[taskTraceDraftState]{Body: &taskTraceDraftState{}}, nil
}

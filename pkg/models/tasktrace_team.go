// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/events"
	"code.vikunja.io/api/pkg/files"
	"code.vikunja.io/api/pkg/modules/avatar"
	"code.vikunja.io/api/pkg/user"
	"code.vikunja.io/api/pkg/web"

	"github.com/google/uuid"
	"golang.org/x/net/html"
	"xorm.io/xorm"
)

const taskTraceTeamSchema = 1

const (
	taskTraceTeamLockWait       = 10 * time.Second
	taskTraceTeamLockHeartbeat  = 5 * time.Second
	taskTraceTeamLockStaleAfter = 30 * time.Second
)

var taskTraceTeamMu sync.Mutex

type TaskTraceTeamRepositoryInfo struct {
	PendingMembers []TaskTraceTeamRepositoryMember `json:"pending_members" readOnly:"true" doc:"Known collaborators whose required access is missing from the local teamData share. Reading status never changes Windows permissions."`
	Path           string                          `json:"path"`
	Paths          []string                        `json:"-"`
	Computer       string                          `json:"computer,omitempty"`
	Candidates     []string                        `json:"candidates"`
	Members        []TaskTraceTeamRepositoryMember `json:"members" readOnly:"true" doc:"Windows accounts with access to teamData and their maximum access level."`
	Shared         bool                            `json:"shared"`
}

const (
	TaskTraceTeamAccessRead  = "read"
	TaskTraceTeamAccessWrite = "write"
)

type TaskTraceTeamRepositoryMember struct {
	AccountName string `json:"account_name" readOnly:"true"`
	Access      string `json:"access" readOnly:"true" enum:"read,write"`
}

type TaskTraceTeamManifest struct {
	ItemRoutes       map[string]taskTraceItemRoute              `json:"item_routes,omitempty"`
	AcceptedComments map[string]string                          `json:"accepted_comments,omitempty"`
	Schema           int                                        `json:"schema"`
	ShareID          string                                     `json:"share_id"`
	RootNode         string                                     `json:"root_node"`
	Owner            string                                     `json:"owner"`
	Members          []string                                   `json:"members"`
	Permissions      map[string][]TaskTraceTeamMemberPermission `json:"permissions,omitempty"`
	Base             map[string]TaskTraceTeamBase               `json:"base,omitempty"`
	AcceptedFields   map[string]string                          `json:"accepted_fields,omitempty"`
	TokenHash        string                                     `json:"token_hash"`
	Created          time.Time                                  `json:"created"`
	Updated          time.Time                                  `json:"updated"`
}

type TaskTraceTeamComment struct {
	References taskTraceReferenceTargets `json:"reference_targets,omitempty"`
	Edits      taskTraceDiscussionEdits  `json:"edits,omitempty"`
	ID         string                    `json:"id"`
	Body       string                    `json:"body"`
	Author     string                    `json:"author"`
	Created    time.Time                 `json:"created"`
	Updated    time.Time                 `json:"updated"`
	Deleted    bool                      `json:"deleted,omitempty"`
}

type TaskTraceTeamAttachment struct {
	// Only populated from the local DB. Never trust a file ID from the wire.
	localSource        *files.File
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Mime               string `json:"mime"`
	Size               uint64 `json:"size"`
	SourceTaskID       int64  `json:"source_task_id"`
	SourceAttachmentID int64  `json:"source_attachment_id"`
}

type TaskTraceTeamTask struct {
	NodeID          string                    `json:"node_id"`
	ParentNode      string                    `json:"parent_node,omitempty"`
	Title           string                    `json:"title"`
	Description     string                    `json:"description"`
	Owner           string                    `json:"owner,omitempty"`
	Assignees       []string                  `json:"assignees,omitempty"`
	Done            bool                      `json:"done"`
	Status          TaskStatus                `json:"status"`
	PercentDone     *float64                  `json:"percent_done,omitempty"`
	Outstanding     string                    `json:"outstanding,omitempty"`
	RemovedItems    []string                  `json:"removed_items,omitempty"`
	ProgressArchive taskTraceProgressArchive  `json:"progress_archive,omitempty"`
	Comments        []TaskTraceTeamComment    `json:"comments"`
	Attachments     []TaskTraceTeamAttachment `json:"attachments,omitempty"`
	Updated         time.Time                 `json:"updated"`
}

type TaskTraceTeamSnapshot struct {
	TaskStates     map[string]TaskTraceTeamTaskState `json:"task_states,omitempty"`
	Schema         int                               `json:"schema"`
	ShareID        string                            `json:"share_id"`
	Actor          string                            `json:"actor"`
	DeviceID       string                            `json:"device_id"`
	Updated        time.Time                         `json:"updated"`
	Avatar         string                            `json:"avatar,omitempty"`
	ResolutionAcks map[string]string                 `json:"resolution_acks,omitempty"`
	Base           map[string]TaskTraceTeamBase      `json:"base,omitempty"`
	Tasks          []TaskTraceTeamTask               `json:"tasks"`

	// Bodyless comment tombstones temporarily held across a subtree deletion.
	SuspendedDeletes map[string][]TaskTraceTeamComment `json:"suspended_deletes,omitempty"`
}

type TaskTraceTeamBase struct {
	// Transient only. Filling absent legacy data for comparison does not
	// prove which paragraphs the writer actually saw.
	inferred        bool
	Title           string     `json:"title"`
	Description     string     `json:"description"`
	Done            bool       `json:"done"`
	Status          TaskStatus `json:"status"`
	PercentDone     float64    `json:"percent_done,omitempty"`
	CompletionKnown bool       `json:"completion_known,omitempty"`
	Outstanding     string     `json:"outstanding"`
}

type TaskTraceTeamConflictOption struct {
	Author  string `json:"author"`
	Value   string `json:"value"`
	Preview string `json:"preview,omitempty" readOnly:"true" doc:"Display-only HTML with available local attachment URLs. Submit value when resolving."`
}

type TaskTraceTeamConflict struct {
	LineFields  []int                         `json:"line_fields,omitempty" readOnly:"true" doc:"One-based disputed text lines for description or outstanding note. Paragraphs and explicit line breaks both start a new line. Submit all line selections together."`
	ID          string                        `json:"id"`
	ShareID     string                        `json:"share_id"`
	NodeID      string                        `json:"node_id"`
	TaskID      int64                         `json:"task_id"`
	TaskTitle   string                        `json:"task_title"`
	Field       string                        `json:"field"`
	Base        string                        `json:"base"`
	BasePreview string                        `json:"base_preview,omitempty" readOnly:"true" doc:"Display-only base HTML with local attachment URLs."`
	Options     []TaskTraceTeamConflictOption `json:"options"`
	ItemFields  []string                      `json:"item_fields,omitempty" readOnly:"true" doc:"Independently selectable fields of a multi-field outstanding conflict."`
}

type TaskTraceTeamBinding struct {
	incomingParents       map[string]string                 // New parent nodes awaiting local IDs during this sync only.
	HiddenClean           map[string]string                 `json:"hidden_clean,omitempty"`
	RestoreParents        map[string]int64                  `json:"restore_parents,omitempty"`
	PendingNotices        []taskTracePendingNotice          `json:"pending_notices,omitempty"`
	ImportedNotices       map[string]map[string]string      `json:"imported_notices,omitempty"`
	WriterDeviceID        string                            `json:"writer_device_id,omitempty"`
	PendingRootUID        string                            `json:"pending_root_uid,omitempty"`
	DeniedRead            map[string]bool                   `json:"denied_read,omitempty"`
	TaskStates            map[string]TaskTraceTeamTaskState `json:"task_states,omitempty"`
	ShareID               string                            `json:"share_id"`
	Repository            string                            `json:"repository"`
	ShareLink             string                            `json:"share_link,omitempty"`
	Secret                string                            `json:"secret"`
	Owner                 string                            `json:"owner"`
	Members               []string                          `json:"members"`
	RootTaskID            int64                             `json:"root_task_id"`
	ProjectID             int64                             `json:"project_id"`
	NodeTasks             map[string]int64                  `json:"node_tasks"`
	Base                  map[string]TaskTraceTeamBase      `json:"base"`
	Notify                bool                              `json:"notify"`
	LastSnapshotHash      string                            `json:"last_snapshot_hash,omitempty"`
	LastSync              time.Time                         `json:"last_sync,omitempty"`
	LastError             string                            `json:"last_error,omitempty"`
	Conflicts             []TaskTraceTeamConflict           `json:"conflicts,omitempty"`
	ResolutionAcks        map[string]string                 `json:"resolution_acks,omitempty"`
	ConflictVersions      map[string][]string               `json:"conflict_versions,omitempty"`
	LocalAttachments      map[string]int64                  `json:"local_attachments,omitempty"`
	DuplicateAttachments  map[int64]string                  `json:"duplicate_attachments,omitempty"`
	OutstandingPriorities map[string]int                    `json:"outstanding_priorities,omitempty"`
	DeferredPriorities    map[string]bool                   `json:"deferred_priorities,omitempty"`
}

type taskTraceTeamResolutionRecord struct {
	reviewedSources map[string]string
	RemovedOrigin   *taskTraceRemovedItemOrigin `json:"removed_origin,omitempty"`
	ReviewedDevices map[string]string           `json:"reviewed_devices"`
	PriorReview     string                      `json:"prior_review,omitempty"`
	Compared        []string                    `json:"compared,omitempty"`
	ID              string                      `json:"id"`
	NodeID          string                      `json:"node_id"`
	Field           string                      `json:"field"`
	Value           string                      `json:"value"`
	Updated         time.Time                   `json:"updated"`
}

type taskTraceTeamState struct {
	Schema   int                    `json:"schema"`
	DeviceID string                 `json:"device_id"`
	Bindings []TaskTraceTeamBinding `json:"bindings"`
}

type TaskTraceTeamShareRequest struct {
	CreateShare bool     `json:"-"`
	Elevate     bool     `json:"-"`
	TaskID      int64    `json:"task_id"`
	Members     []string `json:"members"`
}

type TaskTraceTeamImportRequest struct {
	Link      string `json:"link"`
	ProjectID int64  `json:"project_id"`
}

type TaskTraceTeamConfigureRequest struct {
	ShareID string `json:"share_id"`
	Notify  bool   `json:"notify"`
}

type TaskTraceTeamNotificationsReadRequest struct {
	IDs []string `json:"ids" doc:"Notification IDs to mark as read. An empty list marks all currently visible notifications read without deleting them."`
}

type TaskTraceTeamNotificationsDeleteRequest struct {
	IDs []string `json:"ids" doc:"Notification IDs to delete. An empty list clears all currently visible notifications for the current user."`
}

type TaskTraceTeamResolution struct {
	ConflictID  string         `json:"conflict_id"`
	Value       string         `json:"value"`
	ItemChoices map[string]int `json:"item_choices,omitempty" doc:"Leave value empty and select each item_fields entry by index. For line_fields use description:N or replace note with note:N for each line N. Zero selects the base, one selects the first option."`
}

type TaskTraceTeamResolveRequest struct {
	ShareID     string                    `json:"share_id"`
	Resolutions []TaskTraceTeamResolution `json:"resolutions"`
}

type TaskTraceTeamBindingStatus struct {
	Repository           string                          `json:"repository" readOnly:"true" doc:"The actual directory used by this installation for this collaboration binding, not its public link alias."`
	ShareID              string                          `json:"share_id"`
	Owner                string                          `json:"owner"`
	Members              []string                        `json:"members"`
	RootTaskID           int64                           `json:"root_task_id"`
	RootTaskTitle        string                          `json:"root_task_title,omitempty" readOnly:"true" doc:"The local title of the shared task root."`
	TaskIDs              []int64                         `json:"task_ids"`
	Link                 string                          `json:"link"`
	MemberLink           string                          `json:"member_link" readOnly:"true" doc:"A portable link containing the members of this collaboration team."`
	Notify               bool                            `json:"notify"`
	CanManagePermissions bool                            `json:"can_manage_permissions" readOnly:"true" doc:"Whether the current user may change collaboration permissions."`
	PermissionTargets    []TaskTraceTeamPermissionTarget `json:"permission_targets" readOnly:"true" doc:"Task and outstanding-item permissions visible to the current user."`
	LastSync             time.Time                       `json:"last_sync,omitempty"`
	LastError            string                          `json:"last_error,omitempty"`
	Conflicts            []TaskTraceTeamConflict         `json:"conflicts"`
}

type TaskTraceTeamNotification struct {
	origin          *taskTraceNoticeOrigin
	OutstandingID   string    `json:"outstanding_id,omitempty"`
	Read            bool      `json:"read" readOnly:"true" doc:"Whether the current user has read this notification on this installation. Reading keeps the notification in the list."`
	ID              string    `json:"id"`
	ShareID         string    `json:"share_id"`
	Actor           string    `json:"actor"`
	Avatar          string    `json:"avatar,omitempty"`
	TaskTitle       string    `json:"task_title"`
	NodeID          string    `json:"node_id,omitempty"`
	SharedCommentID string    `json:"shared_comment_id,omitempty"`
	TaskID          int64     `json:"task_id,omitempty"`
	CommentID       int64     `json:"comment_id,omitempty"`
	Created         time.Time `json:"created"`
}

type TaskTraceTeamMemberProfile struct {
	Username    string `json:"username"`
	AccountName string `json:"account_name,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Email       string `json:"email,omitempty"`
	Avatar      string `json:"avatar,omitempty"`
}

type TaskTraceTeamStatus struct {
	Enabled           bool                         `json:"enabled"`
	Username          string                       `json:"username"`
	Repository        TaskTraceTeamRepositoryInfo  `json:"repository"`
	UnassignedMembers []string                     `json:"unassigned_members" readOnly:"true" doc:"Accounts with teamData access that do not belong to any collaboration team."`
	Bindings          []TaskTraceTeamBindingStatus `json:"bindings"`
	Conflicts         []TaskTraceTeamConflict      `json:"conflicts"`
	Notifications     []TaskTraceTeamNotification  `json:"notifications"`
	Profiles          []TaskTraceTeamMemberProfile `json:"profiles"`
}

type taskTraceTeamLink struct {
	Schema       int      `json:"schema"`
	Repository   string   `json:"repository"`
	Repositories []string `json:"repositories,omitempty"`
	ShareID      string   `json:"share_id"`
	Secret       string   `json:"secret"`
}

var taskTraceTeamMarker = regexp.MustCompile(`<!--tasktrace-team:([A-Za-z0-9_-]+)-->`)

func taskTraceTeamRoot() string {
	if root := strings.TrimSpace(os.Getenv("TASKTRACE_TEAM_ROOT")); root != "" {
		return root
	}
	if root := strings.TrimSpace(os.Getenv("TASKTRACE_PACKAGE_ROOT")); root != "" {
		return filepath.Join(root, "teamData")
	}
	return ""
}

func taskTraceTeamStatePath() string {
	root := strings.TrimSpace(os.Getenv("TASKTRACE_DATA_ROOT"))
	if root == "" {
		return ""
	}
	return filepath.Join(root, "team-sync.json")
}

func taskTraceTeamEnabled() bool { return taskTraceTeamRoot() != "" && taskTraceTeamStatePath() != "" }

func taskTraceTeamReadJSON(path string, value interface{}) error {
	b, err := taskTraceTeamReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, value)
}

func taskTraceTeamWriteJSON(path string, value interface{}) error {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp-" + uuid.NewString()
	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	removeTemp := true
	defer func() {
		_ = file.Close()
		if removeTemp {
			_ = os.Remove(tmp)
		}
	}()
	if written, writeErr := file.Write(b); writeErr != nil {
		return writeErr
	} else if written != len(b) {
		return io.ErrShortWrite
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err := taskTraceTeamReplaceFile(tmp, path); err != nil {
		return err
	}
	removeTemp = false
	return nil
}

func taskTraceTeamAcquireShareLock(binding *TaskTraceTeamBinding) (func(), error) {
	return taskTraceTeamAcquireShareLockWithin(binding, taskTraceTeamLockWait)
}

const taskTraceLockRetryLimit = 3

func taskTraceTeamAcquireShareLockWithin(binding *TaskTraceTeamBinding, wait time.Duration) (func(), error) {
	path := filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), ".tasktrace-write.lock")
	deadline := time.Now().Add(wait)
	retries := 0
	for {
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			return taskTraceTeamStartShareLock(file)
		}
		delay := 50 * time.Millisecond
		if !os.IsExist(err) {
			// A Windows file marked for deletion can still reject CREATE_NEW
			// until the last handle closes. Preserve persistent access errors.
			if !taskTraceTeamTransientFileError(err) || retries >= taskTraceLockRetryLimit || !time.Now().Before(deadline) {
				return nil, err
			}
			delay <<= retries
			retries++
		} else {
			if info, statErr := os.Stat(path); statErr == nil && time.Since(info.ModTime()) > taskTraceTeamLockStaleAfter {
				if removeErr := os.Remove(path); removeErr == nil || os.IsNotExist(removeErr) {
					continue
				}
			}
			if !time.Now().Before(deadline) {
				return nil, errTaskTraceShareBusy
			}
		}
		time.Sleep(min(delay, time.Until(deadline)))
	}
}

func taskTraceTeamStartShareLock(file *os.File) (func(), error) {
	path, token := file.Name(), uuid.NewString()
	_, err := fmt.Fprintf(file, "%s\n%d\n", token, time.Now().UTC().UnixNano())
	if err == nil {
		err = file.Sync()
	}
	if err != nil {
		// A partial token cannot prove ownership. Match the file identity
		// before cleaning up a failed initialization.
		created, statErr := file.Stat()
		_ = file.Close()
		if current, readErr := os.Stat(path); statErr == nil && readErr == nil && os.SameFile(created, current) {
			_ = os.Remove(path)
		}
		return nil, err
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(taskTraceTeamLockHeartbeat)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				content, readErr := os.ReadFile(path)
				if taskTraceTeamTransientFileError(readErr) {
					continue
				}
				if readErr != nil || !strings.HasPrefix(string(content), token+"\n") {
					return
				}
				now := time.Now()
				_ = os.Chtimes(path, now, now)
			case <-stop:
				return
			}
		}
	}()
	return sync.OnceFunc(func() {
		close(stop)
		<-done
		_ = file.Close()
		taskTraceTeamReleaseShareLock(path, token)
	}), nil
}

// Another reader can momentarily deny deletion on Windows. Check the token
// again on every retry so a replacement lock belongs only to its new writer.
func taskTraceTeamReleaseShareLock(path, token string) {
	for attempt := 0; ; attempt++ {
		content, err := os.ReadFile(path)
		if err == nil {
			if !strings.HasPrefix(string(content), token+"\n") {
				return
			}
			err = os.Remove(path)
		}
		if attempt >= taskTraceLockRetryLimit || !taskTraceTeamTransientFileError(err) {
			return
		}
		time.Sleep(10 * time.Millisecond << attempt)
	}
}

func taskTraceTeamLoadState() (taskTraceTeamState, error) {
	state := taskTraceTeamState{Schema: taskTraceTeamSchema, Bindings: []TaskTraceTeamBinding{}}
	path := taskTraceTeamStatePath()
	if path == "" {
		return state, errors.New("TaskTrace team sync is unavailable")
	}
	if err := taskTraceTeamReadJSON(path, &state); err != nil && !os.IsNotExist(err) {
		return state, err
	}
	if state.DeviceID == "" {
		state.DeviceID = uuid.NewString()
	}
	if state.Schema == 0 {
		state.Schema = taskTraceTeamSchema
	}
	// The JSON file may reach disk just before the SQL transaction commits.
	// A rolled-back root ID can be reused by an unrelated private task.
	for i := len(state.Bindings) - 1; i >= 0; i-- {
		b := &state.Bindings[i]
		if !taskTraceValidWriterID(b.WriterDeviceID) {
			return state, errors.New("invalid collaboration writer identity")
		}
		if b.PendingRootUID == "" {
			continue
		}
		reader := db.NewReadSession()
		var root Task
		found, err := reader.Unscoped().ID(b.RootTaskID).Cols("uid").Get(&root)
		reader.Close()
		if err != nil {
			return state, fmt.Errorf("verify pending team import: %w", err)
		}
		if !found || root.UID != b.PendingRootUID {
			state.Bindings = append(state.Bindings[:i], state.Bindings[i+1:]...)
			continue
		}
		b.PendingRootUID = ""
	}
	return state, nil
}

func taskTraceTeamSaveState(state taskTraceTeamState) error {
	return taskTraceTeamWriteJSON(taskTraceTeamStatePath(), &state)
}

func taskTraceTeamAppendRepository(paths []string, value string) []string {
	value = strings.TrimRight(strings.Trim(strings.TrimSpace(value), "\"'"), `\/`)
	if value == "" {
		return paths
	}
	for _, existing := range paths {
		if strings.EqualFold(existing, value) {
			return paths
		}
	}
	return append(paths, value)
}

func taskTraceTeamRepositoryMetadata(root string) TaskTraceTeamRepositoryInfo {
	info := TaskTraceTeamRepositoryInfo{Path: root, Paths: []string{}, Candidates: []string{}, Members: []TaskTraceTeamRepositoryMember{}}
	path := filepath.Join(root, "repository-info.json")
	_ = taskTraceTeamReadJSON(path, &info)
	var aliases struct {
		Paths []string `json:"paths"`
	}
	_ = taskTraceTeamReadJSON(path, &aliases)
	info.Paths = aliases.Paths
	if info.Path == "" {
		info.Path = root
	}
	info.Paths = taskTraceTeamAppendRepository(info.Paths, info.Path)
	return info
}

func taskTraceTeamRepositoryInfo(root string) TaskTraceTeamRepositoryInfo {
	info := taskTraceTeamRepositoryMetadata(root)
	if members, err := taskTraceTeamListWindowsAccess(root); err == nil {
		info.Members = taskTraceTeamFilterRepositoryMembers(members)
		info.Candidates = taskTraceTeamRepositoryMemberNames(info.Members)
		info.Shared = taskTraceWindowsAccessCache.isShared(root)
		if sharedPath := taskTraceWindowsAccessCache.sharePath(root); sharedPath != "" {
			info.Path = sharedPath
			info.Paths = taskTraceTeamAppendRepository(info.Paths, sharedPath)
		}
	}
	return info
}

func taskTraceTeamRepositoryInfoCached(root string) TaskTraceTeamRepositoryInfo {
	info := taskTraceTeamRepositoryMetadata(root)
	if members, ok := taskTraceWindowsAccessCache.cached(root); ok {
		info.Members = taskTraceTeamFilterRepositoryMembers(members)
		info.Candidates = taskTraceTeamRepositoryMemberNames(info.Members)
		info.Shared = taskTraceWindowsAccessCache.isShared(root)
		if sharedPath := taskTraceWindowsAccessCache.sharePath(root); sharedPath != "" {
			info.Path = sharedPath
			info.Paths = taskTraceTeamAppendRepository(info.Paths, sharedPath)
		}
	}
	return info
}

func taskTraceTeamTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func taskTraceTeamRandomSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func taskTraceTeamNormalizeMembers(members []string, owner string) []string {
	seen := map[string]bool{}
	result := make([]string, 0, len(members)+1)
	for _, member := range append([]string{owner}, members...) {
		isOwner := owner != "" && taskTraceTeamMembersEqual(member, owner)
		if !isOwner && len(taskTraceTeamFilterAccessMembers([]string{member})) == 0 {
			continue
		}
		member = taskTraceTeamMembershipName(member)
		if member == "" {
			continue
		}
		key := strings.ToLower(member)
		if !seen[key] {
			seen[key] = true
			result = append(result, member)
		}
	}
	return result
}

func taskTraceTeamEncodeLink(repository, shareID, secret string) string {
	return taskTraceTeamEncodeLinkPaths(repository, nil, shareID, secret)
}

func taskTraceTeamEncodeLinkPaths(repository string, repositories []string, shareID, secret string) string {
	paths := taskTraceTeamAppendRepository(nil, repository)
	for _, candidate := range repositories {
		paths = taskTraceTeamAppendRepository(paths, candidate)
	}
	primary := repository
	if len(paths) > 0 {
		primary = paths[0]
	}
	additional := []string{}
	if len(paths) > 1 {
		additional = paths[1:]
	}
	b, _ := json.Marshal(taskTraceTeamLink{Schema: taskTraceTeamSchema, Repository: primary, Repositories: additional, ShareID: shareID, Secret: secret})
	return "tasktrace-team://import/" + base64.RawURLEncoding.EncodeToString(b)
}

func taskTraceTeamDecodeLink(link string) (taskTraceTeamLink, error) {
	var parsed taskTraceTeamLink
	prefix := "tasktrace-team://import/"
	link = strings.TrimSpace(link)
	if !strings.HasPrefix(strings.ToLower(link), prefix) {
		return parsed, errors.New("invalid TaskTrace task link")
	}
	b, err := base64.RawURLEncoding.DecodeString(link[len(prefix):])
	if err != nil {
		return parsed, errors.New("invalid TaskTrace task link")
	}
	if err := json.Unmarshal(b, &parsed); err != nil || parsed.Schema != taskTraceTeamSchema || parsed.ShareID == "" || parsed.Repository == "" || parsed.Secret == "" {
		return parsed, errors.New("invalid TaskTrace task link")
	}
	return parsed, nil
}

func taskTraceTeamRepositoryCandidates(link taskTraceTeamLink, override string) []string {
	result := []string{}
	override = strings.TrimRight(strings.Trim(strings.TrimSpace(override), "\"'"), `\/`)
	if strings.HasPrefix(override, `\\`) {
		remainder := strings.TrimPrefix(override, `\\`)
		if !strings.ContainsAny(remainder, `\/`) {
			result = taskTraceTeamAppendRepository(result, override+`\teamData`)
		}
	}
	result = taskTraceTeamAppendRepository(result, override)
	result = taskTraceTeamAppendRepository(result, link.Repository)
	for _, repository := range link.Repositories {
		result = taskTraceTeamAppendRepository(result, repository)
	}
	return result
}

func taskTraceTeamReadLinkedManifest(link taskTraceTeamLink, override string) (string, TaskTraceTeamManifest, error) {
	var manifest TaskTraceTeamManifest
	candidates := taskTraceTeamRepositoryCandidates(link, override)
	var lastErr error
	for _, repository := range candidates {
		manifest = TaskTraceTeamManifest{}
		err := taskTraceTeamReadManifest(filepath.Join(taskTraceTeamShareDir(repository, link.ShareID), "manifest.json"), &manifest)
		if err == nil {
			return repository, manifest, nil
		}
		lastErr = err
	}
	if len(candidates) == 0 {
		return "", manifest, errors.New("team repository address is missing")
	}
	return "", manifest, fmt.Errorf("无法读取团队共享目录（已尝试 %s）。请确认共享目录地址形如 \\\\10.143.58.8\\teamData，并且当前 Windows 用户具有读写权限：%w", strings.Join(candidates, "、"), lastErr)
}

func taskTraceTeamShareDir(repository, shareID string) string {
	return filepath.Join(repository, "tasks", shareID)
}

func taskTraceTeamSnapshotPath(binding *TaskTraceTeamBinding, actor, device string) string {
	actor = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			return r
		}
		return '_'
	}, actor)
	return filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "actors", actor, device+".json")
}

func taskTraceTeamFindBinding(state *taskTraceTeamState, shareID string) *TaskTraceTeamBinding {
	for i := range state.Bindings {
		if state.Bindings[i].ShareID == shareID {
			return &state.Bindings[i]
		}
	}
	return nil
}

func taskTraceTeamNodeForTask(binding *TaskTraceTeamBinding, taskID int64) string {
	for node, id := range binding.NodeTasks {
		if id == taskID {
			return node
		}
	}
	return ""
}

func taskTraceTeamSubtree(s *xorm.Session, root int64) ([]int64, map[int64]int64, error) {
	return taskTraceTeamWalkSubtree(s, root, nil)
}

func taskTraceTeamWalkSubtree(s *xorm.Session, root int64, include func(Task) bool) ([]int64, map[int64]int64, error) {
	ids := []int64{}
	parents := map[int64]int64{}
	seen := map[int64]bool{}
	visiting := map[int64]bool{}
	var walk func(int64, int) error
	walk = func(id int64, depth int) error {
		if visiting[id] {
			return fmt.Errorf("task hierarchy contains a cycle at task %d", id)
		}
		if seen[id] {
			return nil
		}
		if depth > MaxTaskHierarchyDepth {
			return fmt.Errorf("task hierarchy exceeds %d levels at task %d", MaxTaskHierarchyDepth, id)
		}
		visiting[id] = true
		defer delete(visiting, id)
		seen[id] = true
		ids = append(ids, id)
		var relations []*TaskRelation
		if err := s.Where("task_id = ? AND relation_kind = ?", id, RelationKindSubtask).Find(&relations); err != nil {
			return err
		}
		sort.Slice(relations, func(i, j int) bool { return relations[i].OtherTaskID < relations[j].OtherTaskID })
		for _, relation := range relations {
			child, err := GetTaskByIDSimple(s, relation.OtherTaskID)
			if err != nil {
				if IsErrTaskDoesNotExist(err) {
					continue
				}
				return err
			}
			if include != nil && !include(child) {
				continue
			}
			if previous := parents[relation.OtherTaskID]; previous == 0 || id < previous {
				parents[relation.OtherTaskID] = id
			}
			if err := walk(relation.OtherTaskID, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return ids, parents, walk(root, 1)
}

type taskTraceTeamMarkerValue struct {
	ID     string `json:"id"`
	Author string `json:"author"`
	Editor string `json:"editor,omitempty"`
}

// A copied daily entry retains its hidden comment ID. Inside a checklist,
// operation snapshot or progress reference it belongs to the quoted source,
// never to the enclosing record. Older editors also placed a record's own
// marker before its references, so requiring a trailing marker loses identity.
// Remove only the exact comment bytes to keep retries and attachment URLs intact.
func taskTraceTeamWithoutQuotedMarkers(body string) string {
	_, rest, marked := strings.Cut(body, "<!--tasktrace-team:")
	if !marked {
		return body
	}
	if _, tail, closed := strings.Cut(rest, "-->"); !closed || strings.TrimSpace(tail) == "" {
		return body
	}

	checklist := taskTraceTeamIsOutstanding(body)
	reader := html.NewTokenizer(strings.NewReader(body))
	var result strings.Builder
	var container string
	depth, offset, cursor := 0, 0, 0
	for {
		kind := reader.Next()
		start := offset
		offset += len(reader.Raw())
		switch kind {
		case html.ErrorToken:
			if cursor == 0 {
				return body
			}
			result.WriteString(body[cursor:])
			return result.String()
		case html.TextToken, html.SelfClosingTagToken, html.DoctypeToken:
			continue
		case html.StartTagToken:
			token := reader.Token()
			if depth > 0 {
				if token.Data == container {
					depth++
				}
				continue
			}
			node := &html.Node{Type: html.ElementNode, Data: token.Data, Attr: token.Attr}
			if (checklist && (token.Data == "ul" || token.Data == "li")) || taskTraceOutstandingNoteNode(node) ||
				taskTraceAttribute(node, "data-tasktrace-review-change") == "1" ||
				taskTraceAttribute(node, "data-tasktrace-reference") == "1" {
				container, depth = token.Data, 1
			}
		case html.EndTagToken:
			if depth > 0 && reader.Token().Data == container {
				depth--
			}
		case html.CommentToken:
			if depth > 0 && taskTraceTeamMarker.Match(reader.Raw()) {
				result.WriteString(body[cursor:start])
				cursor = offset
			}
		}
	}
}

func taskTraceTeamReadMarker(body string) (taskTraceTeamMarkerValue, bool) {
	match := taskTraceTeamMarker.FindStringSubmatch(taskTraceTeamWithoutQuotedMarkers(body))
	if len(match) != 2 {
		return taskTraceTeamMarkerValue{}, false
	}
	b, err := base64.RawURLEncoding.DecodeString(match[1])
	if err != nil {
		return taskTraceTeamMarkerValue{}, false
	}
	var value taskTraceTeamMarkerValue
	if json.Unmarshal(b, &value) != nil || value.ID == "" {
		return taskTraceTeamMarkerValue{}, false
	}
	return value, true
}

func taskTraceTeamAddMarker(body, id, author string) string {
	body = taskTraceTeamWithoutQuotedMarkers(body)
	if _, ok := taskTraceTeamReadMarker(body); ok {
		return body
	}
	b, _ := json.Marshal(taskTraceTeamMarkerValue{ID: id, Author: author})
	return body + "<!--tasktrace-team:" + base64.RawURLEncoding.EncodeToString(b) + "-->"
}

func taskTraceTeamIsOutstanding(body string) bool {
	doc, err := html.Parse(strings.NewReader(body))
	return err == nil && taskTraceIsOutstandingDocument(doc)
}

func taskTraceTeamOutstandingNodes(body string) (*html.Node, []*html.Node) {
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return nil, nil
	}
	if taskTraceOutstandingHistoryNode(doc) != nil {
		return doc, nil
	}
	list := taskTraceOutstandingListInDocument(doc, taskTraceFirstHeading(doc))
	if list == nil {
		// Older snapshots and the state parser also pass bare LI fragments.
		for node := range doc.Descendants() {
			if node.Type == html.ElementNode && node.Data == "li" {
				list = node.Parent
				break
			}
		}
	}
	if list == nil {
		return doc, nil
	}
	return doc, taskTraceOutstandingRows(list, true)
}

// Both editors use item-N for unnamed rows. Reserve every explicit ID
// first so an earlier unnamed row cannot overwrite a later named one.
// Share this rule with moves and local reads before the first team sync.
func taskTraceOutstandingRows(list *html.Node, repairIDs bool) []*html.Node {
	// A heading or the first tagged bullet may be inside an item's rich note.
	for parent := range list.Ancestors() {
		if parent.Type == html.ElementNode && parent.Data == "li" {
			list = parent.Parent
		}
	}
	var nodes []*html.Node
	reserved := make(map[string]*html.Node)
	for child := range list.ChildNodes() {
		if child.Type != html.ElementNode || child.Data != "li" {
			continue
		}
		taskTraceRestoreOutstandingState(child)
		nodes = append(nodes, child)
		if id := taskTraceAttribute(child, "data-id"); repairIDs && id != "" && reserved[id] == nil {
			reserved[id] = child
		}
	}
	if !repairIDs {
		return nodes
	}
	for index, node := range nodes {
		if reserved[taskTraceAttribute(node, "data-id")] == node {
			continue
		}
		prefix := "item-" + strconv.Itoa(index)
		id := prefix
		for suffix := 1; reserved[id] != nil; suffix++ {
			id = prefix + "-" + strconv.Itoa(suffix)
		}
		reserved[id] = node
		node.Attr = slices.DeleteFunc(node.Attr, func(attr html.Attribute) bool { return attr.Key == "data-id" })
		node.Attr = append(node.Attr, html.Attribute{
			Key: "data-id",
			Val: id,
		})
	}
	return nodes
}

func taskTraceTeamRenderDocument(doc *html.Node) string {
	if doc == nil {
		return ""
	}
	var body *html.Node
	taskTraceWalk(doc, func(node *html.Node) {
		if body == nil && node.Type == html.ElementNode && node.Data == "body" {
			body = node
		}
	})
	if body == nil {
		return ""
	}
	return taskTraceInnerHTML(body)
}

func taskTraceTeamOutstandingItems(body string) (map[string]string, []string) {
	items := map[string]string{}
	order := []string{}
	_, nodes := taskTraceTeamOutstandingNodes(body)
	for _, node := range nodes {
		id := taskTraceAttribute(node, "data-id")
		if _, exists := items[id]; !exists {
			order = append(order, id)
		}
		content := taskTraceInnerHTML(node)
		state := taskTraceTeamOutstandingStateAttributes(node)
		if state != "" {
			content = `<span data-tasktrace-outstanding-state="true" hidden` + state + `></span>` + content
		}
		items[id] = content
	}
	return items, order
}

// Older peers copied a hidden state span along with the item body. A later
// edit may have written just one field to the LI. Prefer explicit outer values
// (including false, zero and empty) independently for each related group.
func taskTraceRestoreOutstandingState(row *html.Node) {
	var marker *html.Node
	for child := row.FirstChild; child != nil; {
		next := child.NextSibling
		if child.Type == html.ElementNode && child.Data == "span" && taskTraceAttribute(child, "data-tasktrace-outstanding-state") == "true" {
			marker = child
			row.RemoveChild(child)
		}
		child = next
	}
	if marker == nil {
		return
	}

	has := func(key string) bool {
		return slices.ContainsFunc(row.Attr, func(a html.Attribute) bool { return a.Key == key })
	}
	restore := func(key string) {
		if value := taskTraceAttribute(marker, key); value != "" && !has(key) {
			row.Attr = append(row.Attr, html.Attribute{Key: key, Val: value})
		}
	}
	if !has("data-done") && taskTraceAttribute(marker, "data-done") == "true" {
		restore("data-done")
		restore("data-completed-at")
	}
	if taskTraceAttribute(row, "data-done") != "true" {
		row.Attr = slices.DeleteFunc(row.Attr, func(a html.Attribute) bool { return a.Key == "data-completed-at" })
	}
	if !has("data-reminder") && !has("data-reminder-repeat") {
		restore("data-reminder")
		restore("data-reminder-repeat")
	}
	restore("data-progress")
}

// Keep shared item state in the merged value. A hidden span also survives older
// peers that copied only inner HTML; the normal list always uses LI attributes.
func taskTraceTeamOutstandingStateAttributes(node *html.Node) string {
	var state strings.Builder
	for _, key := range []string{"data-done", "data-completed-at", "data-reminder", "data-reminder-repeat", "data-progress"} {
		value := taskTraceAttribute(node, key)
		if value == "" || ((key == "data-done" || key == "data-completed-at") && taskTraceAttribute(node, "data-done") != "true") {
			continue
		}
		state.WriteString(` ` + key + `="` + html.EscapeString(value) + `"`)
	}
	return state.String()
}

// Only direct children of this synthetic row encode the item's state.
// Lists and markers pasted into rich notes belong to the note.
func taskTraceTeamOutstandingValueRow(content string) *html.Node {
	if !strings.Contains(content, "data-tasktrace-outstanding-state") {
		return nil
	}
	_, nodes := taskTraceTeamOutstandingNodes(`<ul><li data-id="state">` + content + `</li></ul>`)
	if len(nodes) == 0 {
		return nil
	}
	return nodes[0]
}

func taskTraceTeamOutstandingState(content string) (string, string) {
	root := taskTraceTeamOutstandingValueRow(content)
	if root == nil {
		return content, ""
	}
	return taskTraceInnerHTML(root), taskTraceTeamOutstandingStateAttributes(root)
}

func taskTraceTeamOutstandingHTML(items map[string]string, order []string) string {
	if len(items) == 0 {
		return ""
	}
	seen := map[string]bool{}
	ids := make([]string, 0, len(items))
	for _, id := range order {
		if _, ok := items[id]; ok && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	extra := []string{}
	for id := range items {
		if !seen[id] {
			extra = append(extra, id)
		}
	}
	sort.Strings(extra)
	ids = append(ids, extra...)
	var body strings.Builder
	body.WriteString(`<h3 ` + taskTraceOutstandingTypeAttribute + `="` + taskTraceOutstandingType + `">TaskTrace 遗留事项清单</h3><ul>`)
	for _, id := range ids {
		body.WriteString(`<li data-id="`)
		body.WriteString(html.EscapeString(id))
		content, state := taskTraceTeamOutstandingState(items[id])
		body.WriteString(`"` + state + `>`)
		body.WriteString(content)
		body.WriteString("</li>")
	}
	body.WriteString("</ul>")
	return body.String()
}

// Outstanding priorities are a personal display preference. They deliberately do
// not participate in the shared field value above, but must survive rebuilding a
// collaborative outstanding list on this device.
func taskTraceTeamOutstandingPriorities(body string) map[string]string {
	priorities := map[string]string{}
	_, nodes := taskTraceTeamOutstandingNodes(body)
	for _, node := range nodes {
		id := taskTraceAttribute(node, "data-id")
		if value := taskTraceAttribute(node, "data-priority"); len(value) == 1 && value[0] >= '0' && value[0] <= '9' {
			priorities[id] = value
		}
	}
	return priorities
}

func taskTraceTeamOutstandingPriorityKey(nodeID, outstandingID string) string {
	return nodeID + ":" + outstandingID
}

func taskTraceTeamRememberOutstandingPriorities(binding *TaskTraceTeamBinding, snapshot TaskTraceTeamSnapshot) {
	if binding.OutstandingPriorities == nil {
		binding.OutstandingPriorities = map[string]int{}
	}
	for _, task := range snapshot.Tasks {
		for id, value := range taskTraceTeamOutstandingPriorities(task.Outstanding) {
			parsed, err := strconv.Atoi(value)
			if err == nil && parsed >= 0 && parsed <= 9 {
				binding.OutstandingPriorities[taskTraceTeamOutstandingPriorityKey(task.NodeID, id)] = parsed
			}
		}
	}
}

func taskTraceTeamRememberedOutstandingPriorities(binding *TaskTraceTeamBinding, nodeID string) map[string]string {
	result := map[string]string{}
	for key, value := range binding.OutstandingPriorities {
		prefix := nodeID + ":"
		if strings.HasPrefix(key, prefix) && value >= 0 && value <= 9 {
			result[strings.TrimPrefix(key, prefix)] = strconv.Itoa(value)
		}
	}
	return result
}

func taskTraceTeamApplyOutstandingPriorities(body string, priorities map[string]string) string {
	if len(priorities) == 0 {
		return body
	}
	doc, nodes := taskTraceTeamOutstandingNodes(body)
	for _, node := range nodes {
		priority, ok := priorities[taskTraceAttribute(node, "data-id")]
		if !ok {
			continue
		}
		updated := false
		for index := range node.Attr {
			if node.Attr[index].Key == "data-priority" {
				node.Attr[index].Val = priority
				updated = true
			}
		}
		if !updated {
			node.Attr = append(node.Attr, html.Attribute{Key: "data-priority", Val: priority})
		}
	}
	return taskTraceTeamRenderDocument(doc)
}

func taskTraceTeamStripOutstandingPriorities(body string) string {
	if !strings.Contains(body, "data-priority") {
		return body
	}
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return body
	}
	for node := range doc.Descendants() {
		if node.Type != html.ElementNode || (node.Data != "li" && (node.Data != "span" || taskTraceAttribute(node, "data-tasktrace-outstanding-state") != "true")) {
			continue
		}
		attributes := node.Attr[:0]
		for _, attribute := range node.Attr {
			if attribute.Key != "data-priority" {
				attributes = append(attributes, attribute)
			}
		}
		node.Attr = attributes
	}
	return taskTraceTeamRenderDocument(doc)
}

func taskTraceTeamCommentID(shareID, nodeID string, comment *TaskComment, actor string) string {
	if marker, ok := taskTraceTeamReadMarker(comment.Comment); ok {
		return marker.ID
	}
	source := shareID + "\x00" + nodeID + "\x00" + actor + "\x00" + strconv.FormatInt(comment.ID, 10) + "\x00" + comment.Created.UTC().Format(time.RFC3339Nano)
	sum := sha256.Sum256([]byte(source))
	return hex.EncodeToString(sum[:16])
}

func taskTraceTeamAttachmentBlobPath(binding *TaskTraceTeamBinding, id string) string {
	return filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "attachments", id)
}

func taskTraceTeamLocalAttachmentKey(nodeID, attachmentID string) string {
	return nodeID + ":" + attachmentID
}

func taskTraceTeamExportAttachments(s *xorm.Session, binding *TaskTraceTeamBinding, taskID int64, nodeID string, recovery ...*taskTraceBlobRecovery) ([]TaskTraceTeamAttachment, error) {
	attachments, err := getTaskAttachmentsByTaskIDs(s, []int64{taskID})
	if err != nil {
		return nil, err
	}
	if binding.LocalAttachments == nil {
		binding.LocalAttachments = map[string]int64{}
	}
	context := &taskTraceBlobRecovery{}
	if len(recovery) > 0 && recovery[0] != nil {
		context = recovery[0]
	}
	result := make([]TaskTraceTeamAttachment, 0, len(attachments))
	for _, attachment := range attachments {
		if attachment.File == nil {
			// Omitting the mapping here exports local numeric URLs as if
			// they belonged to every recipient, even on an unrelated edit.
			repaired, err := context.recoverMetadata(s, binding, nodeID, attachment)
			if err != nil {
				return nil, fmt.Errorf("restore local attachment metadata (task %d, attachment %d): %w", taskID, attachment.ID, err)
			}
			result = append(result, repaired)
			continue
		}
		var id string
		var size uint64
		err := attachment.File.LoadFileByID()
		if err == nil {
			id, size, err = taskTraceTeamCopyAttachment(io.Discard, attachment.File.File)
			_ = attachment.File.File.Close()
			if err == nil && (size != attachment.File.Size || context.changed(binding, nodeID, attachment.ID, id)) {
				err = errors.New("local attachment failed integrity check")
			}
		}
		if err != nil {
			if context.manifest != nil && (files.IsErrFileDoesNotExist(err) || id != "") {
				restored, restoreErr := context.recover(binding, nodeID, attachment, id)
				if restoreErr == nil {
					result = append(result, restored)
					continue
				}
				err = errors.Join(err, restoreErr)
			}
			return nil, fmt.Errorf("read local attachment %q (task %d, attachment %d): %w", attachment.File.Name, taskID, attachment.ID, err)
		}
		// Keep every source id even when multiple attachments have identical
		// bytes. HTML may reference any of them and every source must be
		// rewritten to the one local attachment selected above.
		result = append(result, TaskTraceTeamAttachment{localSource: attachment.File, ID: id, Name: attachment.File.Name, Mime: attachment.File.Mime, Size: size, SourceTaskID: taskID, SourceAttachmentID: attachment.ID})
	}
	result = taskTraceTeamRefreshAttachmentBindings(binding, nodeID, result)
	sort.Slice(result, func(i, j int) bool {
		return taskTraceTeamAttachmentSourceKey(result[i]) < taskTraceTeamAttachmentSourceKey(result[j])
	})
	return result, nil
}

// A publish can reach another computer before the local database and
// binding commit. Retrying must publish the same node, even after a rename.
// Existing bindings (including the original random IDs) are never remapped.
func taskTraceNewSharedNode(shareID, actor, device string, task Task) string {
	key := strings.Join([]string{"tasktrace-node-v1", shareID, strings.ToLower(taskTraceTeamMembershipName(actor)), device, strconv.FormatInt(task.ID, 10), task.UID}, "\x00")
	return uuid.NewHash(sha256.New(), uuid.NameSpaceOID, []byte(key), 8).String()
}

func taskTraceTeamBuildSnapshot(s *xorm.Session, binding *TaskTraceTeamBinding, actor, device string) (TaskTraceTeamSnapshot, error) {
	return taskTraceTeamBuildSnapshotFrom(s, binding, actor, device, nil)
}

func taskTraceTeamSnapshotTree(s *xorm.Session, binding *TaskTraceTeamBinding, actor, device string) ([]int64, map[int64]int64, error) {
	if binding.NodeTasks == nil {
		binding.NodeTasks = map[string]int64{}
	}
	roots := []int64{binding.RootTaskID}
	for _, taskID := range binding.NodeTasks {
		if taskID != 0 && taskID != binding.RootTaskID {
			roots = append(roots, taskID)
		}
	}
	additionalRoots := roots[1:]
	sort.Slice(additionalRoots, func(i, j int) bool { return additionalRoots[i] < additionalRoots[j] })
	ids := []int64{}
	parents := map[int64]int64{}
	seen := map[int64]bool{}
	for _, root := range roots {
		if taskTraceTeamTaskDeleted(binding, taskTraceTeamNodeForTask(binding, root)) {
			continue
		}
		subtreeIDs, subtreeParents, err := taskTraceTeamWalkSubtree(s, root, func(task Task) bool {
			return task.TaskTraceSharedParentID == nil || taskTraceTeamNodeForTask(binding, task.ID) != ""
		})
		if err != nil {
			return nil, nil, err
		}
		for _, taskID := range subtreeIDs {
			if !seen[taskID] {
				seen[taskID] = true
				ids = append(ids, taskID)
			}
		}
		for child, parent := range subtreeParents {
			if previous := parents[child]; previous == 0 || parent < previous {
				parents[child] = parent
			}
		}
	}
	for _, taskID := range ids {
		if taskTraceTeamNodeForTask(binding, taskID) == "" {
			task, err := GetTaskByIDSimple(s, taskID)
			if err != nil {
				return nil, nil, err
			}
			node := taskTraceNewSharedNode(binding.ShareID, actor, device, task)
			if existing, ok := binding.NodeTasks[node]; ok && existing != taskID {
				return nil, nil, errors.New("shared task identity is already mapped to a different task")
			}
			binding.NodeTasks[node] = taskID
		}
	}
	return ids, parents, nil
}

func taskTraceTeamSnapshotPeople(s *xorm.Session, task Task, actor, node string, manifest *TaskTraceTeamManifest) (string, []string) {
	owner := actor
	if task.CreatedByID != 0 {
		if createdBy, ownerErr := user.GetUserByID(s, task.CreatedByID); ownerErr == nil && createdBy.Username != "" {
			owner = createdBy.Username
		}
	}
	assignees := []string{}
	if rows, assigneeErr := getRawTaskAssigneesForTasks(s, []int64{task.ID}); assigneeErr == nil {
		for _, row := range rows {
			if row.Username != "" {
				assignees = append(assignees, row.Username)
			}
		}
		sort.Slice(assignees, func(i, j int) bool { return strings.ToLower(assignees[i]) < strings.ToLower(assignees[j]) })
	}
	if manifest != nil {
		if permissions := manifest.Permissions[taskTraceTeamPermissionKey(node, "")]; len(permissions) > 0 {
			owner = taskTraceTeamPermissionOwner(permissions, owner)
			assignees = taskTraceTeamPermissionAssignees(permissions)
		}
	}
	return owner, assignees
}

func taskTraceTeamBuildSnapshotFrom(s *xorm.Session, binding *TaskTraceTeamBinding, actor, device string, previous *TaskTraceTeamSnapshot) (TaskTraceTeamSnapshot, error) {
	ids, parents, err := taskTraceTeamSnapshotTree(s, binding, actor, device)
	if err != nil {
		return TaskTraceTeamSnapshot{}, err
	}
	suspended, err := taskTraceTeamSuspendedBranches(s, binding)
	if err != nil {
		return TaskTraceTeamSnapshot{}, err
	}
	var manifest TaskTraceTeamManifest
	manifestAvailable := taskTraceTeamReadManifest(filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "manifest.json"), &manifest) == nil
	recovery := &taskTraceBlobRecovery{actor: actor, device: binding.writerDevice(device), previous: previous}
	if manifestAvailable {
		recovery.manifest = &manifest
	}
	acks := map[string]string{}
	for key, value := range binding.ResolutionAcks {
		acks[key] = value
	}
	base := make(map[string]TaskTraceTeamBase, len(binding.Base))
	for node, value := range binding.Base {
		value.Outstanding = taskTraceTeamStripOutstandingPriorities(value.Outstanding)
		base[node] = value
	}
	snapshot := TaskTraceTeamSnapshot{TaskStates: taskTraceTeamCopyTaskStates(binding.TaskStates), Schema: taskTraceTeamSchema, ShareID: binding.ShareID, Actor: actor, DeviceID: binding.writerDevice(device), Updated: time.Now().UTC(), Avatar: taskTraceTeamAvatarDataURI(s, actor), ResolutionAcks: acks, Base: base, Tasks: []TaskTraceTeamTask{}}
	for _, taskID := range ids {
		task, err := GetTaskByIDSimple(s, taskID)
		if err != nil {
			return snapshot, err
		}
		if task.TaskTraceViewPruned {
			continue
		}
		node := taskTraceTeamNodeForTask(binding, taskID)
		if suspended[node] {
			continue
		}
		parentID := parents[taskID]
		if task.TaskTraceSharedParentID != nil {
			parentID = *task.TaskTraceSharedParentID
		}
		parentNode := taskTraceTeamNodeForTask(binding, parentID)
		if incoming := binding.incomingParents[node]; incoming != "" {
			parentNode = incoming
		}
		// Synchronization needs the complete state, not a UI page. A negative
		// perPage still uses the default limit; page zero disables pagination.
		// Omitting the canonical list here would publish a false deletion.
		comments, _, _, err := getAllCommentsForTasksWithoutPermissionCheck(s, []int64{taskID}, "", 0, 0, "asc")
		if err != nil {
			return snapshot, err
		}
		attachments, err := taskTraceTeamExportAttachments(s, binding, taskID, node, recovery)
		if err != nil {
			return snapshot, err
		}
		owner, assignees := taskTraceTeamSnapshotPeople(s, task, actor, node, recovery.manifest)
		shared := TaskTraceTeamTask{NodeID: node, ParentNode: parentNode, Title: task.Title, Description: task.Description, Owner: owner, Assignees: assignees, Done: task.Done, Status: task.Status, PercentDone: taskTraceCompletionPointer(task.PercentDone), Updated: task.Updated, Comments: []TaskTraceTeamComment{}, Attachments: attachments}
		var outstandingID int64
		localIDs := make([]int64, 0, len(comments))
		for _, comment := range comments {
			// Personal priority changes are local history, never team content.
			if taskTraceOutstandingLocalActivity(comment.Comment) {
				continue
			}
			author := actor
			if marker, ok := taskTraceTeamReadMarker(comment.Comment); ok && marker.Author != "" {
				author = marker.Author
			} else if comment.Author != nil && comment.Author.Username != "" {
				author = comment.Author.Username
			}
			id := taskTraceTeamCommentID(binding.ShareID, node, comment, author)
			if taskTraceTeamIsOutstanding(comment.Comment) {
				// Match the web/floating canonical list selection. Imported comment
				// timestamps may be out of order and must not revive an older list.
				if comment.ID > outstandingID {
					shared.Outstanding = taskTraceTeamAddMarker(comment.Comment, id, author)
					outstandingID = comment.ID
				}
				continue
			}
			localIDs = append(localIDs, comment.ID)
			body := taskTraceTeamQuoteHistory(comment.Comment)
			shared.Comments = append(shared.Comments, TaskTraceTeamComment{ID: id, Body: taskTraceTeamAddMarker(body, id, author), Author: author, Created: comment.Created, Updated: comment.Updated})
		}
		taskTraceExportReferences(task.ID, shared.Comments, localIDs)
		snapshot.Tasks = append(snapshot.Tasks, shared)
	}
	if err := taskTraceCollectItemRemovals(s, &snapshot); err != nil {
		return snapshot, err
	}
	archives, err := taskTraceReadProgressArchives(s, 0)
	if err != nil {
		return snapshot, err
	}
	for i := range snapshot.Tasks {
		task := &snapshot.Tasks[i]
		task.ProgressArchive = archives[binding.NodeTasks[task.NodeID]]
	}
	return snapshot, nil
}

func taskTraceTeamAvatarDataURI(s *xorm.Session, username string) string {
	data, mime, err := avatar.GetAvatarForUsername(s, username, 64)
	if err != nil || len(data) == 0 || !taskTraceTeamAvatarMime[mime] {
		return ""
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

var taskTraceTeamAvatarMime = map[string]bool{
	"image/bmp":  true,
	"image/gif":  true,
	"image/jpeg": true,
	"image/png":  true,
	"image/tiff": true,
}

func taskTraceTeamSafeAvatar(value string) string {
	for mime := range taskTraceTeamAvatarMime {
		if strings.HasPrefix(value, "data:"+mime+";base64,") {
			return value
		}
	}
	return ""
}

func taskTraceTeamSnapshotHash(snapshot TaskTraceTeamSnapshot) string {
	normalized := snapshot
	normalized.Updated = time.Time{}
	normalized.Avatar = ""
	normalized.Base = nil
	normalized = taskTraceTeamWithoutPersonalPriorities(normalized)
	b, err := json.Marshal(normalized)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type taskTraceTeamProgressChange struct {
	NodeID    string
	TaskTitle string
	Comment   TaskTraceTeamComment
}

func taskTraceTeamCommentContent(body string) string {
	return strings.TrimSpace(taskTraceTeamMarker.ReplaceAllString(body, ""))
}

func taskTraceTeamProgressChanges(previous *TaskTraceTeamSnapshot, current TaskTraceTeamSnapshot, actor string) []taskTraceTeamProgressChange {
	if previous == nil {
		return nil
	}
	prior := taskTraceTeamTaskMap(*previous)
	var changes []taskTraceTeamProgressChange
	for _, task := range current.Tasks {
		old := prior[task.NodeID]
		seen := make(map[string]TaskTraceTeamComment, len(old.Comments))
		for _, row := range old.Comments {
			seen[row.ID] = row
		}
		for _, comment := range task.Comments {
			if comment.Deleted || comment.ID == "" {
				continue
			}
			previousRow, exists := seen[comment.ID]
			if exists {
				before, after := taskTraceTeamCommentContent(previousRow.Body), taskTraceTeamCommentContent(comment.Body)
				if before == after || taskTraceTeamCanonicalAttachmentPaths(before, old.Attachments) == taskTraceTeamCanonicalAttachmentPaths(after, task.Attachments) {
					continue
				}
			}
			// Progress revisions keep the original author. An in-place edit
			// also keeps its existing marker, but advances this device's clock.
			writer := comment.Author
			if marker, ok := taskTraceTeamReadMarker(comment.Body); ok && marker.ID == comment.ID && strings.TrimSpace(marker.Editor) != "" {
				writer = marker.Editor
			}
			edited := exists && current.DeviceID != "" && comment.Edits[current.DeviceID] > previousRow.Edits[current.DeviceID]
			if !edited && !taskTraceTeamMembersEqual(writer, actor) {
				continue
			}
			changes = append(changes, taskTraceTeamProgressChange{
				NodeID:    task.NodeID,
				TaskTitle: task.Title,
				Comment:   comment,
			})
		}
	}
	return changes
}

func taskTraceTeamProgressNotificationID(shareID, actor string, change *taskTraceTeamProgressChange) string {
	when := change.Comment.Updated
	if when.IsZero() {
		when = change.Comment.Created
	}
	source := strings.Join([]string{
		shareID,
		strings.ToLower(actor),
		change.NodeID,
		change.Comment.ID,
		when.UTC().Format(time.RFC3339Nano),
		taskTraceTeamCommentContent(change.Comment.Body),
	}, "\x00")
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(source)).String()
}

func taskTraceTeamBaseFromSnapshot(snapshot TaskTraceTeamSnapshot) map[string]TaskTraceTeamBase {
	base := map[string]TaskTraceTeamBase{}
	for _, task := range snapshot.Tasks {
		base[task.NodeID] = TaskTraceTeamBase{
			Title:           task.Title,
			Description:     taskTraceTeamCanonicalHTML(task.Description, task.Attachments),
			Done:            task.Done,
			Status:          task.Status,
			PercentDone:     taskTraceCompletionValue(task.PercentDone),
			CompletionKnown: task.PercentDone != nil,
			Outstanding:     taskTraceTeamCanonicalHTML(taskTraceTeamStripOutstandingPriorities(task.Outstanding), task.Attachments),
		}
	}
	return base
}

func taskTraceTeamCanonicalizeBase(base map[string]TaskTraceTeamBase, snapshot TaskTraceTeamSnapshot) map[string]TaskTraceTeamBase {
	result := make(map[string]TaskTraceTeamBase, len(base))
	tasks := taskTraceTeamTaskMap(snapshot)
	for node, value := range base {
		task := tasks[node]
		value.Description = taskTraceTeamCanonicalHTML(value.Description, task.Attachments)
		value.Outstanding = taskTraceTeamCanonicalHTML(taskTraceTeamStripOutstandingPriorities(value.Outstanding), task.Attachments)
		result[node] = value
	}
	return result
}

func taskTraceTeamCopyBase(base map[string]TaskTraceTeamBase) map[string]TaskTraceTeamBase {
	result := make(map[string]TaskTraceTeamBase, len(base))
	for node, value := range base {
		result[node] = value
	}
	return result
}

func taskTraceTeamLatestSharedBase(snapshots []TaskTraceTeamSnapshot) map[string]TaskTraceTeamBase {
	var latest *TaskTraceTeamSnapshot
	for index := range snapshots {
		candidate := &snapshots[index]
		if len(candidate.Base) == 0 {
			continue
		}
		candidateKey := strings.ToLower(candidate.Actor) + "\x00" + candidate.DeviceID
		latestKey := ""
		if latest != nil {
			latestKey = strings.ToLower(latest.Actor) + "\x00" + latest.DeviceID
		}
		if latest == nil || candidate.Updated.After(latest.Updated) || (candidate.Updated.Equal(latest.Updated) && candidateKey > latestKey) {
			latest = candidate
		}
	}
	if latest == nil {
		return nil
	}
	return taskTraceTeamCanonicalizeBase(latest.Base, *latest)
}

func taskTraceTeamWithoutPersonalPriorities(snapshot TaskTraceTeamSnapshot) TaskTraceTeamSnapshot {
	snapshot.Tasks = append([]TaskTraceTeamTask(nil), snapshot.Tasks...)
	for i := range snapshot.Tasks {
		snapshot.Tasks[i].Outstanding = taskTraceTeamStripOutstandingPriorities(snapshot.Tasks[i].Outstanding)
	}
	if snapshot.Base != nil {
		snapshot.Base = taskTraceTeamCopyBase(snapshot.Base)
		for node, base := range snapshot.Base {
			base.Outstanding = taskTraceTeamStripOutstandingPriorities(base.Outstanding)
			snapshot.Base[node] = base
		}
	}
	return snapshot
}

func taskTraceTeamWriteSnapshot(binding *TaskTraceTeamBinding, snapshot TaskTraceTeamSnapshot) error {
	return taskTraceTeamPublishSnapshot(binding, snapshot, nil)
}

func taskTraceTeamPublishSnapshot(binding *TaskTraceTeamBinding, snapshot TaskTraceTeamSnapshot, manifest *TaskTraceTeamManifest) error {
	// A provisional publication can still carry a revoked item's previous
	// metadata. Never read or repair that private file on the user's behalf.
	var hidden taskTraceRestrictedFiles
	if manifest != nil && !taskTraceTeamMembersEqual(manifest.Owner, snapshot.Actor) {
		hidden = taskTraceTeamFilterPrivateItems([]TaskTraceTeamSnapshot{snapshot}, manifest, snapshot.Actor)
	}
	var audit taskTraceBlobAudit
	for _, task := range snapshot.Tasks {
		if len(task.Attachments) == 0 || (manifest != nil && !taskTraceTeamCan(manifest, task.NodeID, "", snapshot.Actor, false)) {
			continue
		}
		for _, attachment := range task.Attachments {
			if attachment.localSource == nil || hidden[task.NodeID][attachment.ID] {
				continue
			}
			path := taskTraceTeamAttachmentBlobPath(binding, attachment.ID)
			if err := taskTraceTeamPublishAttachment(path, attachment.localSource, attachment.ID, attachment.Size, &audit); err != nil {
				return err
			}
		}
	}
	// Strip at the actual wire boundary so older recipients cannot inherit a
	// personal priority from raw actor data. Never mutate the caller's snapshot.
	snapshot = taskTraceTeamWithoutPersonalPriorities(snapshot)
	return taskTraceTeamWriteJSON(taskTraceTeamSnapshotPath(binding, snapshot.Actor, snapshot.DeviceID), &snapshot)
}

func taskTraceTeamReadSnapshots(binding *TaskTraceTeamBinding) ([]TaskTraceTeamSnapshot, error) {
	root := filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "actors")
	var result []TaskTraceTeamSnapshot
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.EqualFold(filepath.Ext(path), ".json") {
			return nil
		}
		var snapshot TaskTraceTeamSnapshot
		if err := taskTraceTeamReadJSON(path, &snapshot); err != nil {
			return fmt.Errorf("read member snapshot %s: %w", path, err)
		}
		if snapshot.Schema == taskTraceTeamSchema && snapshot.ShareID == binding.ShareID {
			result = append(result, snapshot)
		}
		return nil
	})
	if os.IsNotExist(err) {
		return result, nil
	}
	return result, err
}

func taskTraceTeamLatestActorSnapshots(snapshots []TaskTraceTeamSnapshot) []TaskTraceTeamSnapshot {
	grouped := map[string][]TaskTraceTeamSnapshot{}
	for _, snapshot := range snapshots {
		key := strings.ToLower(snapshot.Actor)
		grouped[key] = append(grouped[key], snapshot)
	}
	result := make([]TaskTraceTeamSnapshot, 0, len(grouped))
	for _, devices := range grouped {
		sort.Slice(devices, func(i, j int) bool {
			if !devices[i].Updated.Equal(devices[j].Updated) {
				return devices[i].Updated.Before(devices[j].Updated)
			}
			if devices[i].DeviceID != devices[j].DeviceID {
				return devices[i].DeviceID < devices[j].DeviceID
			}
			return taskTraceTeamSnapshotHash(devices[i]) < taskTraceTeamSnapshotHash(devices[j])
		})
		combined := devices[len(devices)-1]
		tasks := map[string]TaskTraceTeamTask{}
		for _, device := range devices {
			for _, task := range device.Tasks {
				previous, exists := tasks[task.NodeID]
				// SQLite stores task timestamps with second precision. When two devices
				// changed within the same second, the later actor snapshot wins the
				// metadata tie while comments from both devices are still retained.
				if !exists || !task.Updated.Before(previous.Updated) {
					if exists {
						task.Comments = append(previous.Comments, task.Comments...)
						task.Attachments = append(previous.Attachments, task.Attachments...)
					}
					tasks[task.NodeID] = task
				} else {
					// A move need not update the task itself. Devices are ordered by snapshot time.
					previous.ParentNode = task.ParentNode
					previous.Comments = append(previous.Comments, task.Comments...)
					previous.Attachments = append(previous.Attachments, task.Attachments...)
					tasks[task.NodeID] = previous
				}
			}
		}
		combined.Tasks = combined.Tasks[:0]
		for _, task := range tasks {
			comments := map[string]TaskTraceTeamComment{}
			for _, comment := range task.Comments {
				if previous, ok := comments[comment.ID]; !ok || taskTraceTeamCommentEventSupersedes(comment, previous) {
					comments[comment.ID] = comment
				}
			}
			task.Comments = task.Comments[:0]
			for _, comment := range comments {
				task.Comments = append(task.Comments, comment)
			}
			sort.Slice(task.Comments, func(i, j int) bool {
				if !task.Comments[i].Created.Equal(task.Comments[j].Created) {
					return task.Comments[i].Created.Before(task.Comments[j].Created)
				}
				return task.Comments[i].ID < task.Comments[j].ID
			})
			attachments := map[string]TaskTraceTeamAttachment{}
			for _, attachment := range task.Attachments {
				attachments[taskTraceTeamAttachmentSourceKey(attachment)] = attachment
			}
			task.Attachments = task.Attachments[:0]
			for _, attachment := range attachments {
				task.Attachments = append(task.Attachments, attachment)
			}
			sort.Slice(task.Attachments, func(i, j int) bool {
				return taskTraceTeamAttachmentSourceKey(task.Attachments[i]) < taskTraceTeamAttachmentSourceKey(task.Attachments[j])
			})
			combined.Tasks = append(combined.Tasks, task)
		}
		sort.Slice(combined.Tasks, func(i, j int) bool { return combined.Tasks[i].NodeID < combined.Tasks[j].NodeID })
		result = append(result, combined)
	}
	sort.Slice(result, func(i, j int) bool { return strings.ToLower(result[i].Actor) < strings.ToLower(result[j].Actor) })
	return result
}

func taskTraceTeamTaskMap(snapshot TaskTraceTeamSnapshot) map[string]TaskTraceTeamTask {
	result := map[string]TaskTraceTeamTask{}
	for _, task := range snapshot.Tasks {
		result[task.NodeID] = task
	}
	return result
}

// taskTraceTeamCommentEventSupersedes resolves concurrent snapshots of the
// same shared comment. A deletion must win a timestamp tie; otherwise an older
// actor snapshot can recreate a progress entry which the task owner deleted.
func taskTraceTeamCommentEventSupersedes(candidate, current TaskTraceTeamComment) bool {
	if candidate.Updated.After(current.Updated) {
		return true
	}
	if !candidate.Updated.Equal(current.Updated) {
		return false
	}
	if candidate.Deleted != current.Deleted {
		return candidate.Deleted
	}
	// Prefer a mapped publication over its legacy copy at the same clock.
	if mapped := candidate.References.mapped(); mapped != current.References.mapped() {
		return mapped
	}
	if (len(candidate.References) > 0) != (len(current.References) > 0) {
		return len(candidate.References) > 0
	}
	// Snapshot files are discovered through filesystem iteration, whose order is
	// not a synchronization contract. Use a stable tie-breaker so two edits with
	// SQLite's same-second timestamp cannot alternate between sync runs.
	candidateKey := strings.Join([]string{candidate.Body, strings.ToLower(candidate.Author), candidate.Created.UTC().Format(time.RFC3339Nano)}, "\x00")
	currentKey := strings.Join([]string{current.Body, strings.ToLower(current.Author), current.Created.UTC().Format(time.RFC3339Nano)}, "\x00")
	return candidateKey > currentKey
}

// Imported edits carry the sender's wall time, which may be ahead. A change
// made after seeing a revision must supersede it even across a clock rollback.
// SQLite persists whole seconds, so a nanosecond increment would not survive.
func taskTraceNextCommentTime(previous, now time.Time) time.Time {
	if !now.Truncate(time.Second).After(previous) {
		return previous.Truncate(time.Second).Add(time.Second)
	}
	return now
}

// taskTraceTeamReconcileLocalCommentEvents turns comments which disappeared
// since the previous snapshot into durable deletion events. Without these
// tombstones another member's older snapshot would recreate a deleted comment
// during the next merge. A restored comment receives a newer event timestamp so
// Undo can intentionally supersede the tombstone.
func taskTraceTeamReconcileLocalCommentEvents(current *TaskTraceTeamSnapshot, previous *TaskTraceTeamSnapshot, now time.Time) map[string]map[string]time.Time {
	return taskTraceTeamReconcileCommentEvents(current, previous, now, true)
}

func taskTraceTeamReconcileCommentEvents(current, previous *TaskTraceTeamSnapshot, now time.Time, localEdits bool) map[string]map[string]time.Time {
	if current == nil || previous == nil {
		return nil
	}
	var reverted map[string]map[string]time.Time
	previousTasks := taskTraceTeamTaskMap(*previous)
	for taskIndex := range current.Tasks {
		task := &current.Tasks[taskIndex]
		oldTask, exists := previousTasks[task.NodeID]
		if !exists {
			continue
		}
		currentByID := make(map[string]int, len(task.Comments))
		for index := range task.Comments {
			currentByID[task.Comments[index].ID] = index
		}
		for _, old := range oldTask.Comments {
			index, stillPresent := currentByID[old.ID]
			if stillPresent {
				task.Comments[index].Edits = old.Edits
				task.Comments[index].keepReferenceTargets(old)
			}
			if old.Deleted {
				if !stillPresent {
					task.Comments = append(task.Comments, old)
					currentByID[old.ID] = len(task.Comments) - 1
					continue
				}
				if localEdits && !task.Comments[index].Deleted && taskTraceDiscussionBody(task.Comments[index].Body) {
					task.Comments[index].Edits = old.Edits.next(current.DeviceID)
				}
				if !task.Comments[index].Deleted && !task.Comments[index].Updated.After(old.Updated) {
					task.Comments[index].Updated = taskTraceNextCommentTime(old.Updated, now)
				}
				continue
			}
			if stillPresent {
				row := &task.Comments[index]
				if localEdits && !row.Deleted && row.trackDiscussionChange(old, task.Attachments, oldTask.Attachments, current.DeviceID, now) {
					if reverted == nil {
						reverted = map[string]map[string]time.Time{}
					}
					if reverted[task.NodeID] == nil {
						reverted[task.NodeID] = map[string]time.Time{}
					}
					reverted[task.NodeID][row.ID] = old.Updated
				}
				continue
			}
			if localEdits && taskTraceDiscussionBody(old.Body) {
				old.Edits = old.Edits.next(current.DeviceID)
			}
			old.Body = ""
			old.References = nil
			old.Deleted = true
			old.Updated = taskTraceNextCommentTime(old.Updated, now)
			task.Comments = append(task.Comments, old)
			currentByID[old.ID] = len(task.Comments) - 1
		}
	}
	return reverted
}

// Compute the body and edit history once. Applying one winner to SQLite and
// reconciling against a different set of events would lose edit ancestry.
func taskTraceTeamLatestCommentEventSnapshot(snapshots []TaskTraceTeamSnapshot, binding *TaskTraceTeamBinding, prior *TaskTraceTeamSnapshot) TaskTraceTeamSnapshot {
	tasks := map[string]map[string]TaskTraceTeamComment{}
	type identity struct{ node, id string }
	heads := map[identity]taskTraceDiscussionHeads{}
	legacy := map[identity]TaskTraceTeamComment{}
	for _, snapshot := range snapshots {
		for _, task := range snapshot.Tasks {
			if tasks[task.NodeID] == nil {
				tasks[task.NodeID] = map[string]TaskTraceTeamComment{}
			}
			for _, comment := range task.Comments {
				if binding != nil {
					comment.Body = taskTraceTeamRewriteAttachments(comment.Body, binding.NodeTasks[task.NodeID], task.Attachments, binding)
				}
				if len(comment.Edits) > 0 {
					key := identity{task.NodeID, comment.ID}
					heads[key] = heads[key].add(comment)
				} else if prior != nil && comment.Updated.After(comment.Created) {
					key := identity{task.NodeID, comment.ID}
					if old, exists := legacy[key]; !exists || taskTraceTeamCommentEventSupersedes(comment, old) {
						legacy[key] = comment
					}
				}
				previous, exists := tasks[task.NodeID][comment.ID]
				if !exists || taskTraceTeamCommentEventSupersedes(comment, previous) {
					tasks[task.NodeID][comment.ID] = comment
				}
			}
		}
	}
	bases := map[identity]TaskTraceTeamComment{}
	if prior != nil && len(heads) > 0 {
		for _, task := range prior.Tasks {
			for _, comment := range task.Comments {
				key := identity{task.NodeID, comment.ID}
				if len(heads[key]) > 1 || (len(heads[key]) > 0 && legacy[key].Updated.After(comment.Updated)) {
					if binding != nil {
						comment.Body = taskTraceTeamRewriteAttachments(comment.Body, binding.NodeTasks[task.NodeID], task.Attachments, binding)
					}
					bases[key] = comment
					if seen, ok := heads[key].withLegacy(comment, legacy[key], prior.DeviceID); ok {
						heads[key] = seen
						winner := tasks[key.node][key.id]
						if len(winner.Edits) == 0 {
							winner.Edits = comment.Edits.next("legacy")
							tasks[key.node][key.id] = winner
						}
					}
				}
			}
		}
	}
	result := TaskTraceTeamSnapshot{Tasks: make([]TaskTraceTeamTask, 0, len(tasks))}
	for nodeID, comments := range tasks {
		task := TaskTraceTeamTask{NodeID: nodeID, Comments: make([]TaskTraceTeamComment, 0, len(comments))}
		for _, comment := range comments {
			key := identity{nodeID, comment.ID}
			task.Comments = append(task.Comments, heads[key].merge(comment, bases[key]))
		}
		result.Tasks = append(result.Tasks, task)
	}
	return result
}

func taskTraceTeamFieldValue(task TaskTraceTeamTask, field string) string {
	if strings.HasPrefix(field, "outstanding:") {
		items, _ := taskTraceTeamOutstandingItems(task.Outstanding)
		return items[strings.TrimPrefix(field, "outstanding:")]
	}
	switch field {
	case "percent_done":
		if task.PercentDone == nil {
			return ""
		}
		return taskTraceCompletionString(*task.PercentDone)
	case "title":
		return task.Title
	case "description":
		return task.Description
	case "done":
		return strconv.FormatBool(task.Done)
	case "status":
		if task.Status != "" {
			return string(task.Status)
		}
		if task.Done {
			return string(TaskStatusDone)
		}
		return string(TaskStatusTodo)
	}
	return ""
}

func taskTraceTeamBaseValue(base TaskTraceTeamBase, field string) string {
	if strings.HasPrefix(field, "outstanding:") {
		items, _ := taskTraceTeamOutstandingItems(base.Outstanding)
		return items[strings.TrimPrefix(field, "outstanding:")]
	}
	switch field {
	case "percent_done":
		return taskTraceCompletionString(base.PercentDone)
	case "title":
		return base.Title
	case "description":
		return base.Description
	case "done":
		return strconv.FormatBool(base.Done)
	case "status":
		if base.Status != "" {
			return string(base.Status)
		}
		if base.Done {
			return string(TaskStatusDone)
		}
		return string(TaskStatusTodo)
	}
	return ""
}

func taskTraceTeamSetBaseValue(base *TaskTraceTeamBase, field, value string) {
	if strings.HasPrefix(field, "outstanding:") {
		items, order := taskTraceTeamOutstandingItems(base.Outstanding)
		id := strings.TrimPrefix(field, "outstanding:")
		if value == "" {
			delete(items, id)
		} else {
			items[id] = value
		}
		base.Outstanding = taskTraceTeamOutstandingHTML(items, order)
		return
	}
	switch field {
	case "percent_done":
		base.PercentDone, _ = strconv.ParseFloat(value, 64)
		base.CompletionKnown = true
	case "title":
		base.Title = value
	case "description":
		base.Description = value
	case "done":
		base.Done, _ = strconv.ParseBool(value)
	case "status":
		base.Status = TaskStatus(value)
		base.Done = base.Status == TaskStatusDone
	}
}

func taskTraceTeamNormalizeText(value string) string {
	var normalized strings.Builder
	normalized.Grow(len(value))
	inWhitespace := false
	for _, r := range strings.ReplaceAll(value, "\r\n", "\n") {
		if unicode.IsSpace(r) {
			if !inWhitespace {
				normalized.WriteByte(' ')
				inWhitespace = true
			}
			continue
		}
		inWhitespace = false
		normalized.WriteRune(r)
	}
	return normalized.String()
}

// Rewrite each original reference once. Repeated substring replacements can
// change 11 when replacing 1, or rewrite the new local ID as another source ID.
var taskTraceTeamAttachmentReference = regexp.MustCompile(`/api/v[12]/tasks/[0-9]+/attachments/[0-9]+|tasktrace-team-attachment:[a-zA-Z0-9_-]+`)

func taskTraceTeamReplaceAttachments(value string, replacements map[string]string) string {
	return taskTraceTeamAttachmentReference.ReplaceAllStringFunc(value, func(source string) string {
		if target := replacements[source]; target != "" {
			return target
		}
		return source
	})
}

func taskTraceTeamCanonicalAttachmentPaths(value string, attachments []TaskTraceTeamAttachment) string {
	if len(attachments) == 0 || !strings.Contains(value, "/attachments/") {
		return value
	}
	targets := make(map[string]string, 2*len(attachments))
	for _, attachment := range attachments {
		if attachment.ID == "" {
			continue
		}
		canonical := "tasktrace-team-attachment:" + attachment.ID
		for _, version := range []string{"v1", "v2"} {
			source := fmt.Sprintf("/api/%s/tasks/%d/attachments/%d", version, attachment.SourceTaskID, attachment.SourceAttachmentID)
			if targets[source] == "" {
				targets[source] = canonical
			}
		}
	}
	return taskTraceTeamReplaceAttachments(value, targets)
}

func taskTraceTeamCanonicalHTML(value string, attachments []TaskTraceTeamAttachment) string {
	value = taskTraceTeamCanonicalAttachmentPaths(value, attachments)
	doc, err := html.Parse(strings.NewReader("<div>" + value + "</div>"))
	if err != nil {
		return strings.TrimSpace(taskTraceTeamNormalizeText(value))
	}
	var root *html.Node
	taskTraceWalk(doc, func(node *html.Node) {
		if root == nil && node.Type == html.ElementNode && node.Data == "div" {
			root = node
		}
	})
	if root == nil {
		return strings.TrimSpace(taskTraceTeamNormalizeText(value))
	}
	var normalize func(*html.Node, bool)
	normalize = func(node *html.Node, preserveWhitespace bool) {
		if node.Type == html.ElementNode {
			preserveWhitespace = preserveWhitespace || node.Data == "pre" || node.Data == "code"
			attributes := node.Attr[:0]
			for _, attribute := range node.Attr {
				if attribute.Key == "data-priority" {
					continue
				}
				attributes = append(attributes, attribute)
			}
			node.Attr = attributes
			sort.Slice(node.Attr, func(i, j int) bool {
				if node.Attr[i].Namespace != node.Attr[j].Namespace {
					return node.Attr[i].Namespace < node.Attr[j].Namespace
				}
				if node.Attr[i].Key != node.Attr[j].Key {
					return node.Attr[i].Key < node.Attr[j].Key
				}
				return node.Attr[i].Val < node.Attr[j].Val
			})
		}
		for child := node.FirstChild; child != nil; {
			next := child.NextSibling
			if child.Type == html.CommentNode {
				node.RemoveChild(child)
			} else {
				if child.Type == html.TextNode && !preserveWhitespace {
					child.Data = taskTraceTeamNormalizeText(child.Data)
				}
				normalize(child, preserveWhitespace)
			}
			child = next
		}
	}
	normalize(root, false)
	return strings.TrimSpace(taskTraceInnerHTML(root))
}

func taskTraceTeamCanonicalFieldValue(task TaskTraceTeamTask, field, value string) string {
	if strings.HasPrefix(field, "outstanding:") {
		// Absent metadata in old clients is equivalent to the default zero. Keep
		// explicit zero in canonical values so resetting a nonzero value survives.
		value = taskTraceRetainOutstandingCompletion(value, `<span data-tasktrace-outstanding-state="true" hidden data-progress="0"></span>`)
	}
	if field == "description" || strings.HasPrefix(field, "outstanding:") {
		return taskTraceTeamCanonicalHTML(value, task.Attachments)
	}
	if field == "title" {
		return strings.TrimSpace(strings.ReplaceAll(value, "\r\n", "\n"))
	}
	return value
}

// Two computers belonging to one member can produce different options with
// the same author. Keep their order (and therefore the conflict ID) stable.
func taskTraceTeamSortConflictOptions(options []TaskTraceTeamConflictOption) {
	sort.Slice(options, func(i, j int) bool {
		if options[i].Author == options[j].Author {
			return options[i].Value < options[j].Value
		}
		return options[i].Author < options[j].Author
	})
}

func taskTraceTeamConflictID(shareID, node, field, base string, options []TaskTraceTeamConflictOption) string {
	b, _ := json.Marshal(options)
	// Index zero selects the reviewed base. Its text can change without changing any option.
	if field == "description" || strings.HasPrefix(field, "outstanding:") {
		b = append(b, 0)
		b = append(b, base...)
	}
	sum := sha256.Sum256(append([]byte(shareID+"\x00"+node+"\x00"+field+"\x00"), b...))
	return hex.EncodeToString(sum[:16])
}

const taskTraceTeamSharedVersion = "已同步版本" //nolint:gosmopolitan // Shown as the source of an already synchronized edit.

func taskTraceTeamFindField(snapshots []TaskTraceTeamSnapshot, node, field string, base string, requiredResolution string, localTasks ...TaskTraceTeamTask) (string, []TaskTraceTeamConflictOption, bool) {
	return new(taskTraceMergedText).findField(snapshots, node, field, base, requiredResolution, localTasks...)
}

type taskTraceFieldValueGroup struct {
	value  string
	actors []string
}

type taskTraceFieldVersions struct {
	values                                   map[string]*taskTraceFieldValueGroup
	paragraphs                               []taskTraceParagraphEdit
	paragraphAuthors                         []string
	concurrent, direct, unverified, verified bool
}

// Only a writer that saw an explicit baseline can confirm an older edit.
// Legacy peers may omit status or manual completion entirely.
func taskTraceExplicitField(field, base, next string, prior TaskTraceTeamBase, task TaskTraceTeamTask) bool {
	switch field {
	case "title", "description":
		return base != "" && next != ""
	case "status":
		return prior.Status != "" && task.Status != ""
	case "percent_done":
		return prior.CompletionKnown
	default:
		return false
	}
}

func (v *taskTraceFieldVersions) observe(snapshot TaskTraceTeamSnapshot, node, field, base, baseValue string) {
	task, ok := taskTraceTeamTaskMap(snapshot)[node]
	if !ok || (field == "percent_done" && task.PercentDone == nil) {
		return
	}
	item := strings.HasPrefix(field, "outstanding:")
	value := taskTraceTeamFieldValue(task, field)
	if item {
		value = taskTraceRetainOutstandingCompletion(value, base)
	}
	canonical := taskTraceTeamCanonicalFieldValue(task, field, value)
	if canonical == baseValue {
		return
	}
	before := baseValue
	prior, exists := snapshot.Base[node]
	if exists {
		raw := taskTraceTeamBaseValue(prior, field)
		if item {
			raw = taskTraceRetainOutstandingCompletion(raw, base)
		}
		before = taskTraceTeamCanonicalFieldValue(task, field, raw)
		if !prior.inferred && before == baseValue && taskTraceExplicitField(field, baseValue, canonical, prior, task) {
			v.direct = true
		}
	}
	if canonical == before {
		return
	}
	v.concurrent = v.concurrent || before != baseValue
	// Permission filtering can fill missing legacy fields with the shared
	// value. Keep new items and explicit removals on their usual paths.
	if prior.inferred && baseValue != "" && (!item || canonical != "") {
		v.unverified = true
	} else {
		v.verified = true
	}
	if field == "description" {
		if !exists || prior.inferred {
			before = ""
		}
		v.paragraphs = append(v.paragraphs, taskTraceParagraphEdit{before, canonical})
		v.paragraphAuthors = append(v.paragraphAuthors, snapshot.Actor)
	}
	if v.values[canonical] == nil {
		// Resolve the original author's image paths before combining the
		// attachment tables. Numeric URLs are local to each computer.
		if field == "description" || item {
			value = taskTraceTeamCanonicalAttachmentPaths(value, task.Attachments)
		}
		v.values[canonical] = &taskTraceFieldValueGroup{value: value}
	}
	v.values[canonical].actors = append(v.values[canonical].actors, snapshot.Actor)
}

func (result *taskTraceMergedText) findField(snapshots []TaskTraceTeamSnapshot, node, field string, base string, requiredResolution string, localTasks ...TaskTraceTeamTask) (string, []TaskTraceTeamConflictOption, bool) {
	baseTask := TaskTraceTeamTask{}
	if len(localTasks) > 0 {
		baseTask = localTasks[0]
	} else {
		for _, snapshot := range snapshots {
			task, ok := taskTraceTeamTaskMap(snapshot)[node]
			if ok && taskTraceTeamFieldValue(task, field) == base {
				baseTask = task
				break
			}
		}
	}
	baseValue := taskTraceTeamCanonicalFieldValue(baseTask, field, base)
	key := node + ":" + field
	v := taskTraceFieldVersions{values: map[string]*taskTraceFieldValueGroup{}}
	for _, snapshot := range snapshots {
		if requiredResolution == "" || snapshot.ResolutionAcks[key] == requiredResolution {
			v.observe(snapshot, node, field, base, baseValue)
		}
	}
	values, paragraphs, paragraphAuthors := v.values, v.paragraphs, v.paragraphAuthors
	concurrentWithCanonical := v.concurrent
	if len(values) == 0 {
		return base, nil, false
	}
	if len(values) == 1 && v.unverified && !v.verified {
		concurrentWithCanonical = true
	}
	if len(values) == 1 && (!concurrentWithCanonical || v.direct) {
		for _, grouped := range values {
			return grouped.value, nil, false
		}
	}
	if plan, ok := taskTracePlanParagraphs(baseValue, paragraphs); ok {
		if !plan.disputed {
			result.edits, result.value = paragraphs, plan.base
			return plan.base, nil, false
		}
		// Present alternatives for the disputed paragraphs only. Selecting
		// the shared version must also preserve independent contributions.
		projected := map[string]*taskTraceFieldValueGroup{}
		for i, choice := range plan.choices {
			if choice == plan.base {
				continue
			}
			if projected[choice] == nil {
				projected[choice] = &taskTraceFieldValueGroup{value: choice}
			}
			projected[choice].actors = append(projected[choice].actors, paragraphAuthors[i])
		}
		if len(projected) > 1 || (len(projected) > 0 && plan.sharedChoice) {
			base, baseValue = plan.base, plan.base
			values, concurrentWithCanonical = projected, plan.sharedChoice
		}
	}
	if concurrentWithCanonical {
		values[baseValue] = &taskTraceFieldValueGroup{value: base, actors: []string{taskTraceTeamSharedVersion}}
	}
	options := make([]TaskTraceTeamConflictOption, 0, len(values))
	for _, grouped := range values {
		sort.Strings(grouped.actors)
		options = append(options, TaskTraceTeamConflictOption{Author: strings.Join(grouped.actors, "、"), Value: grouped.value})
	}
	taskTraceTeamSortConflictOptions(options)
	return base, options, true
}

func taskTraceTeamResolutionPath(binding *TaskTraceTeamBinding) string {
	return filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "resolutions.json")
}

func taskTraceTeamReadResolutions(binding *TaskTraceTeamBinding) (map[string]taskTraceTeamResolutionRecord, error) {
	result := map[string]taskTraceTeamResolutionRecord{}
	err := taskTraceTeamReadJSON(taskTraceTeamResolutionPath(binding), &result)
	if os.IsNotExist(err) {
		return result, nil
	}
	return result, err
}

func taskTraceTeamWriteResolutions(binding *TaskTraceTeamBinding, records map[string]taskTraceTeamResolutionRecord) error {
	return taskTraceTeamWriteJSON(taskTraceTeamResolutionPath(binding), &records)
}

func taskTraceTeamLocalResolutionValue(binding *TaskTraceTeamBinding, nodeID, value string) (string, error) {
	snapshots, err := taskTraceTeamReadSnapshots(binding)
	if err != nil {
		return "", err
	}
	rows := make([]struct {
		actor string
		task  TaskTraceTeamTask
	}, 0, len(snapshots))
	for _, snapshot := range snapshots {
		for _, task := range snapshot.Tasks {
			if task.NodeID == nodeID {
				rows = append(rows, struct {
					actor string
					task  TaskTraceTeamTask
				}{actor: snapshot.Actor, task: task})
			}
		}
	}
	return taskTraceTeamRewriteAttachments(value, binding.NodeTasks[nodeID], taskTraceTeamAllAttachments(rows), binding), nil
}

func taskTraceTeamApplyResolution(s *xorm.Session, a web.Auth, binding *TaskTraceTeamBinding, record taskTraceTeamResolutionRecord) error {
	taskID := binding.NodeTasks[record.NodeID]
	if taskID == 0 {
		return nil
	}
	base := binding.Base[record.NodeID]
	value := record.Value
	if record.Field == "description" || strings.HasPrefix(record.Field, "outstanding:") {
		var err error
		value, err = taskTraceTeamLocalResolutionValue(binding, record.NodeID, value)
		if err != nil {
			return err
		}
	}
	switch record.Field {
	case "percent_done":
		base.PercentDone, _ = strconv.ParseFloat(value, 64)
		base.CompletionKnown = true
	case "title":
		base.Title = value
	case "description":
		base.Description = value
	case "done":
		base.Done, _ = strconv.ParseBool(value)
		if base.Done {
			base.Status = TaskStatusDone
		} else if base.Status == TaskStatusDone || base.Status == "" {
			base.Status = TaskStatusTodo
		}
	case "status":
		base.Status = TaskStatus(value)
		base.Done = base.Status == TaskStatusDone
	default:
		if strings.HasPrefix(record.Field, "outstanding:") {
			items, order := taskTraceTeamOutstandingItems(base.Outstanding)
			id := strings.TrimPrefix(record.Field, "outstanding:")
			if value == "" {
				delete(items, id)
			} else {
				items[id] = value
			}
			base.Outstanding = taskTraceTeamOutstandingHTML(items, order)
		}
	}
	if strings.HasPrefix(record.Field, "outstanding:") {
		binding.Base[record.NodeID] = base
		// The baseline may predate items saved since the last sync or included
		// in a restored backup. Resolve only the selected item in the live list;
		// replacing the whole list with the baseline silently loses those saves.
		list, err := taskTraceReadOutstanding(s, taskID)
		if err != nil {
			return err
		}
		id := strings.TrimPrefix(record.Field, "outstanding:")
		if err := taskTraceDropRemovalCheckpoint(s, taskTraceRemovalCheckpoint(binding.ShareID, record.NodeID, id)); err != nil {
			return err
		}
		index := taskTraceFindItem(list.items, id)
		// LI attributes take precedence over the transport span. Keep the
		// personal priority but replace all shared state with the chosen value.
		content, metadata := taskTraceTeamOutstandingState(value)
		if index >= 0 {
			if value == "" {
				list.items = append(list.items[:index], list.items[index+1:]...)
			} else {
				metadata += ` data-priority="` + taskTraceOutstandingItemAttribute(list.items[index], "data-priority") + `"`
				list.items[index] = taskTraceOutstandingItem{id: id, content: content, metadata: metadata}
			}
		} else if value != "" {
			list.items = append(list.items, taskTraceOutstandingItem{id: id, content: content, metadata: metadata})
		}
		if len(list.items) == 0 {
			return taskTraceTeamUpsertOutstanding(s, a, taskID, "")
		}
		doer, err := user.GetFromAuth(a)
		if err != nil {
			return err
		}
		task, err := GetTaskByIDSimple(s, taskID)
		if err != nil {
			return err
		}
		_, err = taskTraceWriteOutstanding(s, a, doer, task, list)
		return err
	}
	stored, err := GetTaskByIDSimple(s, taskID)
	if err != nil {
		return err
	}
	if base.Status == "" {
		if base.Done {
			base.Status = TaskStatusDone
		} else {
			base.Status = TaskStatusTodo
		}
	}
	binding.Base[record.NodeID] = base
	switch record.Field {
	case "percent_done":
		stored.PercentDone = base.PercentDone
	case "title":
		stored.Title = base.Title
	case "description":
		stored.Description = base.Description
	case "done", "status":
		stored.Done, stored.Status = base.Done, base.Status
	}
	return taskTraceTeamApplyTaskFields(s, a, taskID, stored.Title, stored.Description, stored.Done, stored.Status, stored.PercentDone)
}

func taskTraceTeamApplyPendingResolutions(s *xorm.Session, a web.Auth, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, records map[string]taskTraceTeamResolutionRecord, actor, device string, pruned map[string]bool, previous *TaskTraceTeamSnapshot) error {
	var before TaskTraceTeamSnapshot
	if binding.ResolutionAcks == nil {
		binding.ResolutionAcks = map[string]string{}
	}
	keys := binding.pendingResolutionKeys(manifest, records, actor, pruned)
	if len(keys) == 0 {
		return nil
	}
	suspended, err := taskTraceTeamSuspendedBranches(s, binding)
	if err != nil {
		return err
	}
	// Only a publication that this exact installation committed is a safe
	// anchor. The share can contain another copy after recovery or migration.
	if previous != nil && (previous.DeviceID != binding.writerDevice(device) || !strings.EqualFold(previous.Actor, actor) ||
		previous.ShareID != binding.ShareID || binding.LastSnapshotHash == "" || taskTraceTeamSnapshotHash(*previous) != binding.LastSnapshotHash) {
		previous = nil
	}
	for _, key := range keys {
		record := records[key]
		// A decision can arrive after a local delete. Defer it without an
		// acknowledgement so an undo can apply it to the restored row.
		if suspended[record.NodeID] {
			continue
		}
		if len(record.Compared) > 0 || (previous != nil && strings.HasPrefix(record.Field, "outstanding:")) {
			if before.Base == nil {
				var err error
				before, err = taskTraceTeamBuildSnapshotFrom(s, binding, actor, device, previous)
				if err != nil {
					return err
				}
			}
			// A decision already applied at a new location must not
			// fabricate another source row when this device reconnects.
			if record.retiredItem(manifest, before) {
				binding.ResolutionAcks[key] = record.ID
				continue
			}
			pendingEdit := record.pendingContentEdit(binding, previous, before, manifest.AcceptedFields)
			if pendingEdit && strings.HasPrefix(record.Field, "outstanding:") {
				if err := record.rebasePendingMove(s, binding, previous, before); err != nil {
					return err
				}
			}
			if pendingEdit || record.unseenEdit(before) {
				// Submit the remaining local changes to the normal merge.
				// Acknowledging the decision must not discard them.
				binding.ResolutionAcks[key] = record.ID
				continue
			}
		}
		if err := taskTraceTeamApplyResolution(s, a, binding, record); err != nil {
			return err
		}
		binding.ResolutionAcks[key] = record.ID
	}
	return nil
}

// Project an accepted snapshot, not a local edit. The shared fields carry
// neither the local reminders, assignees and favorites nor an instruction to
// advance a local recurring task when another device has marked it done.
func taskTraceTeamApplyTaskFields(s *xorm.Session, a web.Auth, taskID int64, title, description string, done bool, status TaskStatus, percentDone ...float64) error {
	if taskID < 1 {
		return ErrTaskDoesNotExist{ID: taskID}
	}
	stored, err := GetTaskSimple(lockingSession(s), &Task{ID: taskID})
	if err != nil {
		return err
	}
	wasDone := stored.Done
	stored.Title = title
	stored.Description = description
	stored.Done = done
	stored.Status = status
	if err := normalizeTaskStatus(&stored, TaskStatusTodo); err != nil {
		return err
	}
	fields := []string{"title", "description", "done", "status"}
	if len(percentDone) > 0 {
		stored.PercentDone = percentDone[0]
		fields = append(fields, "percent_done")
	}

	var views []*ProjectView
	if stored.Done != wasDone {
		stored.DoneAt = time.Time{}
		if stored.Done {
			stored.DoneAt = time.Now()
		}
		fields = append(fields, "done_at")
		if stored.TaskTraceHiddenBy == 0 {
			views, err = lockProjectViewsForPositionUpdate(s, stored.ProjectID)
			if err != nil {
				return err
			}
			views = slices.DeleteFunc(views, func(view *ProjectView) bool {
				return view.ViewKind != ProjectViewKindKanban || view.BucketConfigurationMode != BucketConfigurationModeManual
			})
		}
	}

	// The board reads the task back. Persist its state first so moving it
	// into a done bucket cannot trigger another completion or reset its dates.
	if _, err := s.ID(taskID).Cols(fields...).Update(&stored); err != nil {
		return err
	}
	if err := stored.moveTaskToDoneBuckets(s, a, views); err != nil {
		return err
	}
	if err := triggerTaskUpdatedEventForTaskID(s, a, taskID); err != nil {
		return err
	}
	return updateProjectLastUpdated(s, &Project{ID: stored.ProjectID})
}

func taskTraceTeamDeleteSyncedComment(s *xorm.Session, a web.Auth, comment *TaskComment) error {
	affected, err := s.ID(comment.ID).NoAutoCondition().Delete(&TaskComment{})
	if err != nil {
		return err
	}
	if affected > 0 {
		events.DispatchOnCommit(s, &TaskTraceTaskChangedEvent{
			Task: &Task{ID: comment.TaskID},
			Doer: doerFromAuth(s, a),
		})
	}
	return nil
}

func taskTraceTeamUpsertOutstanding(s *xorm.Session, a web.Auth, taskID int64, body string) error {
	var comments []*TaskComment
	if err := s.Where("task_id = ?", taskID).OrderBy("id desc").Find(&comments); err != nil {
		return err
	}
	var current *TaskComment
	for _, comment := range comments {
		if !taskTraceTeamIsOutstanding(comment.Comment) {
			continue
		}
		if current == nil {
			current = comment
			continue
		}
		// Only one canonical list belongs to a task. Old releases and concurrent
		// syncs could leave additional empty or stale list comments behind.
		if err := taskTraceTeamDeleteSyncedComment(s, a, comment); err != nil {
			return err
		}
	}
	if strings.TrimSpace(body) == "" {
		if current != nil {
			return taskTraceTeamDeleteSyncedComment(s, a, current)
		}
		return nil
	}
	if current != nil {
		if current.Comment == body {
			return nil
		}
		current.Comment = body
		return current.Update(s, a)
	}
	return (&TaskComment{TaskID: taskID, Comment: body}).Create(s, a)
}

func taskTraceTeamLocalCommentsByID(binding *TaskTraceTeamBinding, nodeID, actor string, comments []*TaskComment) (map[string]*TaskComment, []*TaskComment) {
	byID := map[string]*TaskComment{}
	duplicates := []*TaskComment{}
	for _, comment := range comments {
		id := ""
		if marker, ok := taskTraceTeamReadMarker(comment.Comment); ok {
			id = marker.ID
		} else {
			// A newly-created local comment has no team marker yet. Its exported id is
			// deterministic, so index it the same way before reading our own snapshot.
			// This lets the first sync attach the marker instead of creating a duplicate.
			id = taskTraceTeamCommentID(binding.ShareID, nodeID, comment, actor)
		}
		previous := byID[id]
		if previous == nil {
			byID[id] = comment
			continue
		}
		// Releases before the identity fix could create a marked copy beside the
		// original comment. Keep the newest copy (the marked one on a tie) and let
		// the next merge attach a marker if the original wins.
		_, commentMarked := taskTraceTeamReadMarker(comment.Comment)
		_, previousMarked := taskTraceTeamReadMarker(previous.Comment)
		if comment.Updated.After(previous.Updated) || (comment.Updated.Equal(previous.Updated) && commentMarked && !previousMarked) {
			duplicates = append(duplicates, previous)
			byID[id] = comment
		} else {
			duplicates = append(duplicates, comment)
		}
	}
	return byID, duplicates
}

func taskTraceTeamMergeComments(s *xorm.Session, a web.Auth, binding *TaskTraceTeamBinding, nodeID, actor string, taskID int64, remote []TaskTraceTeamComment, access ...taskTraceTeamCommentProjection) error {
	var local []*TaskComment
	if err := s.Where("task_id = ?", taskID).Find(&local); err != nil {
		return err
	}
	var projection taskTraceTeamCommentProjection
	if len(access) > 0 {
		projection = access[0]
	}
	// Outstanding lists are merged per item above, never through the ordinary
	// comment stream. Legacy snapshots (including tombstones without a body)
	// must not recreate, replace, or delete the canonical list afterwards.
	protected := map[string]bool{}
	ordinary := make([]*TaskComment, 0, len(local))
	for _, comment := range local {
		if projection.manifest != nil && taskTraceRestrictedActivity(comment.Comment, nodeID, actor, projection.manifest) {
			// This is a local projection change. The filtered event stream
			// must not publish a deletion to the other collaborators.
			if err := taskTraceTeamDeleteSyncedComment(s, a, comment); err != nil {
				return err
			}
			continue
		}
		if !taskTraceTeamIsOutstanding(comment.Comment) {
			ordinary = append(ordinary, comment)
			continue
		}
		id := taskTraceTeamCommentID(binding.ShareID, nodeID, comment, actor)
		if marker, ok := taskTraceTeamReadMarker(comment.Comment); ok {
			id = marker.ID
		}
		protected[id] = true
	}
	byID, duplicates := taskTraceTeamLocalCommentsByID(binding, nodeID, actor, ordinary)
	for _, duplicate := range duplicates {
		if err := taskTraceTeamDeleteSyncedComment(s, a, duplicate); err != nil {
			return err
		}
	}
	sort.Slice(remote, func(i, j int) bool { return remote[i].Created.Before(remote[j].Created) })
	for _, shared := range remote {
		if protected[shared.ID] || taskTraceTeamIsOutstanding(shared.Body) {
			continue
		}
		if shared.Deleted {
			if existing := byID[shared.ID]; existing != nil && !projection.eventTime(shared.ID, existing.Updated).After(shared.Updated) {
				if err := taskTraceTeamDeleteSyncedComment(s, a, existing); err != nil {
					return err
				}
				delete(byID, shared.ID)
			}
			continue
		}
		body := taskTraceTeamAddMarker(shared.Body, shared.ID, shared.Author)
		if existing := byID[shared.ID]; existing != nil {
			body = shared.References.localBody(body, taskID, byID)
			marker, marked := taskTraceTeamReadMarker(existing.Comment)
			author := actor
			if marked {
				author = marker.Author
			}
			current := TaskTraceTeamComment{ID: shared.ID, Body: taskTraceTeamAddMarker(existing.Comment, shared.ID, author), Author: author, Created: existing.Created, Updated: projection.eventTime(shared.ID, existing.Updated)}
			// Replacing an image is not a text edit. Normalize the known old
			// local URL before the timestamp tie-breaker (e.g. ID 9 -> 10).
			if len(projection.replacements) > 0 {
				current.Body = taskTraceTeamReplaceAttachments(current.Body, projection.replacements)
			}
			current.References = shared.References
			candidate := shared
			candidate.Body = body
			if taskTraceTeamCommentEventSupersedes(candidate, current) {
				current = candidate
			}
			eventTimeChanged := !existing.Updated.Equal(current.Updated)
			if existing.Comment != current.Body {
				existing.Comment = current.Body
				if err := existing.Update(s, a); err != nil {
					return err
				}
				eventTimeChanged = true
			}
			if eventTimeChanged {
				// Import is not another edit. Preserve the originating event clock
				// so a receiving computer cannot make an old body newer than the
				// sender's next edit or deletion. Use the same tie-breaker as snapshots.
				existing.Updated = current.Updated
				if _, err := s.ID(existing.ID).NoAutoTime().Cols("updated").Update(existing); err != nil {
					return err
				}
			}
			continue
		}
		comment := &TaskComment{TaskID: taskID, Comment: body, Created: shared.Created, Updated: shared.Updated}
		if comment.Created.IsZero() {
			comment.Created = time.Now().UTC()
		}
		if comment.Updated.IsZero() {
			comment.Updated = comment.Created
		}
		if err := comment.CreateWithTimestamps(s, a); err != nil {
			return err
		}
		byID[shared.ID] = comment
	}
	return taskTraceFinishReferenceLinks(s, taskID, byID, remote)
}

func taskTraceTeamTaskOrderKey(snapshot TaskTraceTeamSnapshot, task TaskTraceTeamTask) string {
	metadata := task
	metadata.Comments = nil
	metadata.Attachments = nil
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return strings.Join([]string{task.NodeID, strings.ToLower(snapshot.Actor), snapshot.DeviceID}, "\x00")
	}
	return strings.Join([]string{strings.ToLower(snapshot.Actor), snapshot.DeviceID, string(encoded)}, "\x00")
}

// taskTraceTeamMissingTaskPlan merges every collaborator snapshot before it
// creates anything. A single "richest" snapshot is insufficient: a member can
// add a new child while another member still has more old nodes in their tree.
func taskTraceTeamMissingTaskPlan(binding *TaskTraceTeamBinding, snapshots []TaskTraceTeamSnapshot) ([]TaskTraceTeamTask, error) {
	type candidate struct {
		task       TaskTraceTeamTask
		key        string
		parentTime time.Time
		parentKey  string
		fromOwner  bool
	}
	candidates := map[string]candidate{}
	for _, snapshot := range snapshots {
		fromOwner := binding.Owner != "" && taskTraceTeamMembersEqual(snapshot.Actor, binding.Owner)
		for _, task := range snapshot.Tasks {
			if strings.TrimSpace(task.NodeID) == "" {
				return nil, errors.New("shared task contains an empty node id")
			}
			if binding.NodeTasks[task.NodeID] != 0 {
				continue
			}
			key := taskTraceTeamTaskOrderKey(snapshot, task)
			entry, exists := candidates[task.NodeID]
			// Choose placement independently of content. Mixing parent links from
			// unrelated task edits can form a cycle even when each tree is valid.
			parent := entry.task.ParentNode
			if !exists || (fromOwner && !entry.fromOwner) || (fromOwner == entry.fromOwner &&
				(snapshot.Updated.After(entry.parentTime) || (snapshot.Updated.Equal(entry.parentTime) && key > entry.parentKey))) {
				parent = task.ParentNode
				entry.parentTime = snapshot.Updated
				entry.parentKey = key
				entry.fromOwner = fromOwner
			}
			if !exists || task.Updated.After(entry.task.Updated) || (task.Updated.Equal(entry.task.Updated) && key > entry.key) {
				entry.task = task
				entry.key = key
			}
			entry.task.ParentNode = parent
			candidates[task.NodeID] = entry
		}
	}

	state := map[string]uint8{}
	depth := map[string]int{}
	plan := make([]TaskTraceTeamTask, 0, len(candidates))
	var visit func(string) (int, error)
	visit = func(node string) (int, error) {
		if state[node] == 1 {
			return 0, fmt.Errorf("shared task hierarchy contains a cycle at node %s", node)
		}
		if state[node] == 2 {
			return depth[node], nil
		}
		entry, exists := candidates[node]
		if !exists {
			if binding.NodeTasks[node] != 0 {
				return 0, nil
			}
			return 0, fmt.Errorf("shared task node %s refers to missing parent %s", node, node)
		}
		state[node] = 1
		level := 1
		parent := entry.task.ParentNode
		if parent == node {
			return 0, fmt.Errorf("shared task node %s cannot be its own parent", node)
		}
		if parent != "" {
			if binding.NodeTasks[parent] != 0 {
				level = 1
			} else if _, ok := candidates[parent]; ok {
				parentDepth, err := visit(parent)
				if err != nil {
					return 0, err
				}
				level = parentDepth + 1
			} else {
				return 0, fmt.Errorf("shared task node %s refers to missing parent %s", node, parent)
			}
		}
		if level > MaxTaskHierarchyDepth && binding.RootTaskID == 0 {
			return 0, fmt.Errorf("shared task hierarchy exceeds %d levels at node %s", MaxTaskHierarchyDepth, node)
		}
		state[node] = 2
		depth[node] = level
		plan = append(plan, entry.task)
		return level, nil
	}

	nodes := make([]string, 0, len(candidates))
	for node := range candidates {
		nodes = append(nodes, node)
	}
	sort.Strings(nodes)
	for _, node := range nodes {
		if _, err := visit(node); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

// Parents precede children in the plan. If a valid incoming branch does not
// fit the receiver's personal placement, keep it in the repository for retry.
// Never reparent it silently or stop updates on unrelated tasks.
func taskTraceTeamCreateMissingTasks(s *xorm.Session, a web.Auth, binding *TaskTraceTeamBinding, snapshots []TaskTraceTeamSnapshot, excluded map[string]bool) (int, error) {
	if len(snapshots) == 0 {
		return 0, nil
	}
	if binding.NodeTasks == nil {
		binding.NodeTasks = map[string]int64{}
	}
	plan, err := taskTraceTeamMissingTaskPlan(binding, snapshots)
	if err != nil {
		return 0, err
	}
	if excluded == nil {
		excluded = map[string]bool{}
	}
	depths := map[string]int{}
	pending := 0
	for _, shared := range plan {
		if excluded[shared.NodeID] || (excluded[shared.ParentNode] && depths[shared.ParentNode] <= MaxTaskHierarchyDepth) {
			excluded[shared.NodeID] = true
			continue
		}
		depth := 1
		if shared.ParentNode != "" {
			above, ok := depths[shared.ParentNode]
			if !ok {
				above, err = taskHierarchySpan(s, binding.NodeTasks[shared.ParentNode], RelationKindParenttask, 1)
				if err != nil {
					return 0, err
				}
				depths[shared.ParentNode] = above
			}
			depth += above
		}
		depths[shared.NodeID] = depth
		if depth > MaxTaskHierarchyDepth {
			pending++
			excluded[shared.NodeID] = true
		}
	}
	for _, shared := range plan {
		if excluded[shared.NodeID] {
			continue
		}
		task := &Task{Title: shared.Title, Description: shared.Description, ProjectID: binding.ProjectID, Done: shared.Done, Status: shared.Status, PercentDone: taskTraceCompletionValue(shared.PercentDone), Priority: 10 - taskTraceDefaultDisplayPriority()}
		if shared.ParentNode != "" {
			parent, err := GetTaskByIDSimple(s, binding.NodeTasks[shared.ParentNode])
			if err != nil {
				return 0, err
			}
			task.ProjectID, task.TaskTraceHiddenBy = parent.ProjectID, parent.TaskTraceHiddenBy
		}
		if err := task.Create(s, a); err != nil {
			return 0, err
		}
		binding.NodeTasks[shared.NodeID] = task.ID
		if shared.ParentNode != "" {
			relation := &TaskRelation{TaskID: binding.NodeTasks[shared.ParentNode], OtherTaskID: task.ID, RelationKind: RelationKindSubtask}
			if err := relation.Create(s, a); err != nil {
				return 0, err
			}
		}
	}
	return pending, nil
}

func taskTraceTeamEnsureAttachments(s *xorm.Session, a web.Auth, binding *TaskTraceTeamBinding, snapshots []TaskTraceTeamSnapshot, excluded ...map[string]bool) error {
	if binding.LocalAttachments == nil {
		binding.LocalAttachments = map[string]int64{}
	}
	for _, snapshot := range snapshots {
		for _, task := range snapshot.Tasks {
			taskID := binding.NodeTasks[task.NodeID]
			if taskID == 0 || (len(excluded) != 0 && excluded[0][task.NodeID]) {
				continue
			}
			for _, shared := range task.Attachments {
				key := taskTraceTeamLocalAttachmentKey(task.NodeID, shared.ID)
				if shared.ID == "" || binding.LocalAttachments[key] != 0 {
					continue
				}
				localID, err := taskTraceTeamImportAttachment(s, a, binding, taskID, shared)
				if err != nil {
					return err
				}
				binding.LocalAttachments[key] = localID
			}
		}
	}
	return nil
}

func taskTraceTeamRewriteAttachments(body string, taskID int64, attachments []TaskTraceTeamAttachment, binding *TaskTraceTeamBinding) string {
	if len(attachments) == 0 || (!strings.Contains(body, "/attachments/") && !strings.Contains(body, "tasktrace-team-attachment:")) {
		return body
	}
	nodeID := taskTraceTeamNodeForTask(binding, taskID)
	targets := make(map[string]string, 3*len(attachments))
	for _, attachment := range attachments {
		localID := binding.LocalAttachments[taskTraceTeamLocalAttachmentKey(nodeID, attachment.ID)]
		if localID == 0 || attachment.ID == "" {
			continue
		}
		targets["tasktrace-team-attachment:"+attachment.ID] = fmt.Sprintf("/api/v1/tasks/%d/attachments/%d", taskID, localID)
		for _, version := range []string{"v1", "v2"} {
			source := fmt.Sprintf("/api/%s/tasks/%d/attachments/%d", version, attachment.SourceTaskID, attachment.SourceAttachmentID)
			if targets[source] == "" {
				targets[source] = fmt.Sprintf("/api/%s/tasks/%d/attachments/%d", version, taskID, localID)
			}
		}
	}
	return taskTraceTeamReplaceAttachments(body, targets)
}

func taskTraceTeamAttachmentSourceKey(attachment TaskTraceTeamAttachment) string {
	return attachment.ID + ":" + strconv.FormatInt(attachment.SourceTaskID, 10) + ":" + strconv.FormatInt(attachment.SourceAttachmentID, 10)
}

func taskTraceTeamAllAttachments(rows []struct {
	actor string
	task  TaskTraceTeamTask
}) []TaskTraceTeamAttachment {
	bySource := map[string]TaskTraceTeamAttachment{}
	for _, row := range rows {
		for _, attachment := range row.task.Attachments {
			bySource[taskTraceTeamAttachmentSourceKey(attachment)] = attachment
		}
	}
	result := make([]TaskTraceTeamAttachment, 0, len(bySource))
	for _, attachment := range bySource {
		result = append(result, attachment)
	}
	sort.Slice(result, func(i, j int) bool {
		return taskTraceTeamAttachmentSourceKey(result[i]) < taskTraceTeamAttachmentSourceKey(result[j])
	})
	return result
}

func taskTraceTeamValidateBinding(binding *TaskTraceTeamBinding, actor string) error {
	return taskTraceTeamReadBindingManifest(binding, actor, &TaskTraceTeamManifest{})
}

var errTaskTraceMembershipRemoved = errors.New("you are no longer a member of this team task")

func taskTraceTeamReadBindingManifest(binding *TaskTraceTeamBinding, actor string, manifest *TaskTraceTeamManifest) error {
	path := filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "manifest.json")
	if err := taskTraceTeamReadManifest(path, manifest); err != nil {
		return fmt.Errorf("open team repository: %w", err)
	}
	if manifest.ShareID != binding.ShareID || manifest.TokenHash != taskTraceTeamTokenHash(binding.Secret) {
		return errors.New("the task link is invalid or has been revoked")
	}
	for _, member := range manifest.Members {
		if taskTraceTeamMembersEqual(member, actor) {
			binding.Members = manifest.Members
			binding.ShareLink = taskTraceTeamBindingLink(binding)
			return nil
		}
	}
	return errTaskTraceMembershipRemoved
}

func taskTraceTeamPruneMissingTaskMappings(s *xorm.Session, binding *TaskTraceTeamBinding) error {
	for node, taskID := range binding.NodeTasks {
		if _, err := GetTaskByIDSimple(s, taskID); err != nil {
			if taskTraceTeamTaskDeleted(binding, node) {
				continue
			}
			if !IsErrTaskDoesNotExist(err) {
				return err
			}
			if taskID == binding.RootTaskID {
				return errors.New("the collaborative root task was deleted; undo the deletion or import the shared task again")
			}
			delete(binding.NodeTasks, node)
			for key := range binding.LocalAttachments {
				if strings.HasPrefix(key, node+":") {
					delete(binding.LocalAttachments, key)
				}
			}
		}
	}
	return nil
}

//nolint:gocyclo // Existing field merge; reconnection only supplies its previously observed snapshot.
func taskTraceTeamMergeBinding(s *xorm.Session, a web.Auth, state *taskTraceTeamState, binding *TaskTraceTeamBinding, actor string, previousOverride ...*TaskTraceTeamSnapshot) error {
	var manifest TaskTraceTeamManifest
	if err := taskTraceTeamReadBindingManifest(binding, actor, &manifest); err != nil {
		if errors.Is(err, errTaskTraceMembershipRemoved) {
			// A verified removal is distinct from a share being offline.
			if err := db.ReserveWrite(s); err != nil {
				return err
			}
			binding.RestoreParents = nil
			binding.HiddenClean = nil
			binding.LastError = errTaskTraceMembershipRemoved.Error()
			binding.Conflicts = nil
			binding.ConflictVersions = nil
			return taskTraceTeamApplyVisibility(s, a, state, binding, &TaskTraceTeamManifest{}, actor, map[string]bool{})
		}
		return fmt.Errorf("validate team membership: %w", err)
	}
	if err := taskTraceTeamPublishLink(binding, actor, state.Bindings); err != nil {
		return err
	}
	// A background comment listener can commit between our first read and
	// the checkpoint write. SQLite cannot upgrade that stale WAL snapshot,
	// even with a busy timeout. Reserve only after acquiring the share lock
	// and validating the repository, before reading any local rows.
	if err := db.ReserveWrite(s); err != nil {
		return fmt.Errorf("reserve local collaboration write: %w", err)
	}
	removed, err := taskTraceTeamRemovedLocalViews(s, binding)
	if err != nil {
		return err
	}
	pruned := removed.prunedNodes()
	// A copied installation has no pruned rows at its new writer path yet.
	publishedWriter := binding.writerDevice(state.DeviceID)
	checkpoint, previousLocal, recovered, err := taskTraceTeamBeginSync(s, binding, &manifest, actor, state.DeviceID, pruned, false, previousOverride...)
	if err != nil {
		return err
	}
	if err := taskTraceTeamCaptureTaskStates(s, binding, actor); err != nil {
		return err
	}
	if err := taskTraceTeamPruneMissingTaskMappings(s, binding); err != nil {
		return err
	}
	defer func() { binding.incomingParents = nil }()
	snapshots, err := taskTraceTeamPrepareRestores(s, a, binding, &manifest, actor, binding.writerDevice(state.DeviceID))
	if err != nil {
		return fmt.Errorf("prepare restored collaboration data: %w", err)
	}
	if root, err := GetTaskByIDSimple(s, binding.RootTaskID); err == nil {
		binding.ProjectID = root.ProjectID
	}
	resolutions, err := taskTraceTeamReadResolutions(binding)
	if err != nil {
		return err
	}
	if err := taskTraceTeamApplyPendingResolutions(s, a, binding, &manifest, resolutions, actor, state.DeviceID, pruned, previousLocal); err != nil {
		return err
	}
	local, err := taskTraceTeamBuildSnapshotFrom(s, binding, actor, state.DeviceID, previousLocal)
	if err != nil {
		return fmt.Errorf("prepare local collaboration data: %w", err)
	}
	taskTraceTeamRetainReferencedAttachments(binding, &local, previousLocal)
	if len(pruned) != 0 {
		published, err := taskTraceTeamReadPublishedView(binding, actor, publishedWriter)
		if err != nil {
			return err
		}
		previousLocal = taskTraceKeepRemoteViewRows(pruned, previousLocal, published)
		local = *taskTraceKeepRemoteViewRows(pruned, &local, published)
	}
	taskTraceTeamRememberOutstandingPriorities(binding, local)
	manifestPath := filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "manifest.json")
	manifestBaseChanged := false
	if len(manifest.Base) == 0 {
		previousSnapshots, snapshotErr := taskTraceTeamReadSnapshots(binding)
		if snapshotErr != nil {
			return snapshotErr
		}
		manifest.Base = taskTraceTeamLatestSharedBase(previousSnapshots)
		if len(manifest.Base) == 0 {
			manifest.Base = taskTraceTeamCanonicalizeBase(binding.Base, local)
		}
		if len(manifest.Base) == 0 {
			manifest.Base = taskTraceTeamBaseFromSnapshot(local)
		}
		manifestBaseChanged = true
	}
	permissionsChanged, err := taskTraceTeamReconcileManifestPermissions(s, binding, &manifest, local, actor)
	if err != nil {
		return err
	}
	resumed := taskTraceResumeGrantedRoutes(&local, previousLocal, binding, &manifest)
	beforeProtection := local
	taskTraceTeamProtectSnapshotPermissions(&local, previousLocal, &manifest, actor)
	retainPending := removed.unpublishedNodes(beforeProtection, local, &manifest, previousLocal)
	taskTraceTeamRetainRemovedAttachments(removed, retainPending, &local, &manifest, previousLocal)
	pendingRemoved := len(retainPending) != 0
	pendingEdit := taskTraceProtectPendingEdits(beforeProtection, local, previousLocal, &manifest, binding, retainPending)
	pendingEdit = taskTraceHoldMovedEdits(beforeProtection, &manifest, retainPending) || pendingEdit
	heldItems := taskTraceIsolateHeldItems(beforeProtection, previousLocal, binding, &manifest, retainPending, nil, removed)
	pendingCount := len(retainPending)
	moves, err := taskTracePlanItemMoves(s, binding, &manifest, beforeProtection, retainPending)
	if err != nil {
		return err
	}
	taskTracePlanIndependentMoveFiles(moves, binding, &manifest, beforeProtection, previousLocal)
	pendingEdit = pendingEdit || len(retainPending) > pendingCount
	if err := resumed.apply(s, binding, retainPending, moves); err != nil {
		return err
	}
	heldItems.excludePending(retainPending)
	pendingEdit = pendingEdit || len(heldItems) != 0
	heldItems.protect(&local, &manifest)
	if taskTraceApplyMoveRules(&manifest, moves, retainPending) || permissionsChanged {
		if err := taskTraceTeamWriteManifest(manifestPath, &manifest); err != nil {
			return err
		}
	}
	hidden := map[string]bool{}
	// Withheld rows stay intact in SQLite. Do not expose a previously visible
	// item through the old checklist while waiting for permission to merge it.
	for key := range manifest.Permissions {
		node, id, item := strings.Cut(key, taskTraceTeamOutstandingPermissionSeparator)
		if item && retainPending[node] && !taskTraceTeamCan(&manifest, node, id, actor, false) {
			hidden[node] = true
		}
	}
	for node := range binding.NodeTasks {
		// Preserve the previous local base until the node is readable again.
		if hidden[node] || !taskTraceTeamCan(&manifest, node, "", actor, false) {
			retainPending[node] = true
		}
	}
	if len(retainPending) != 0 {
		local = *taskTraceKeepRemoteViewRows(retainPending, &local, previousLocal)
	}
	if len(pruned) != 0 {
		local = *taskTraceKeepRemoteViewRows(pruned, &local, previousLocal)
	}
	revertedTimes := taskTraceTeamReconcileLocalCommentEvents(&local, previousLocal, time.Now().UTC())
	if err := taskTraceTeamCaptureBranchDeletes(s, binding, &manifest, &local, previousLocal); err != nil {
		return err
	}
	taskTraceTeamKeepSuspendedDeletes(&local, previousLocal, &manifest, nil)
	pendingEdit = taskTraceTeamProtectAttachments(&local, &manifest, previousLocal) || pendingEdit
	localHash := taskTraceTeamSnapshotHash(local)
	localChanged := binding.LastSnapshotHash != "" && binding.LastSnapshotHash != localHash
	if err := taskTraceJournalNewChildren(checkpoint, binding, local); err != nil {
		return err
	}
	if err := taskTraceTeamPublishSnapshot(binding, local, &manifest); err != nil {
		return err
	}
	if snapshots == nil {
		snapshots, err = taskTraceTeamReadSnapshots(binding)
		if err != nil {
			return fmt.Errorf("read member updates: %w", err)
		}
	} else {
		// The share is locked. Only this device's snapshot changed since
		// checking for a restore, so reuse the other devices' snapshots.
		snapshots = append(snapshots, taskTraceTeamWithoutPersonalPriorities(local))
	}
	// Keep each device snapshot during the three-way merge. One user may edit
	// different fields on two computers at the same time; collapsing both into
	// the newest whole-task snapshot would silently discard the older device's
	// independent field change. Comments and attachments are deduplicated below.
	observedSnapshots := snapshots
	lastPublished := previousLocal
	// Journal recovery and repository migration can supply a different
	// baseline from the last published snapshot. Never discard its receipts.
	if !localChanged || recovered || len(previousOverride) > 0 {
		lastPublished = nil
	}
	receiptCount := len(manifest.AcceptedFields)
	snapshots = taskTraceTeamAcknowledgeSnapshots(snapshots, &manifest, lastPublished)
	if len(manifest.AcceptedFields) != receiptCount {
		manifestBaseChanged = true
	}
	snapshots = taskTraceTeamFilterSnapshotsPermissions(snapshots, binding, &manifest)
	if taskTraceCommitLocations(&manifest, &beforeProtection, moves, retainPending, resolutions, observedSnapshots) {
		manifestBaseChanged = true
	}
	snapshots, err = taskTraceTeamApplyTaskStates(s, a, binding, &manifest, snapshots, actor)
	if err != nil {
		return err
	}
	suspended, err := taskTraceTeamSuspendedBranches(s, binding)
	if err != nil {
		return err
	}
	excluded := removed.prunedNodes()
	for node := range suspended {
		excluded[node] = true
		if !taskTraceTeamTaskDeleted(binding, node) {
			hidden[node] = true
		}
	}
	if err := taskTraceTeamApplyVisibility(s, a, state, binding, &manifest, actor, hidden); err != nil {
		return err
	}
	if len(binding.RestoreParents) != 0 {
		if err := taskTraceTeamRestoreProjects(s, a, binding); err != nil {
			return err
		}
	}
	for node := range taskTraceTeamUnreadable(&manifest, actor, snapshots) {
		excluded[node] = true
	}
	for node := range retainPending {
		excluded[node] = true
	}
	deferredNodes, err := taskTraceTeamCreateMissingTasks(s, a, binding, snapshots, excluded)
	if err != nil {
		return fmt.Errorf("import shared tasks: %w", err)
	}
	for node, parent := range binding.incomingParents {
		if id, target := binding.NodeTasks[node], binding.NodeTasks[parent]; id > 0 && target > 0 && !excluded[node] && !excluded[parent] {
			if err := taskTraceTeamSetSharedParent(s, id, target); err != nil {
				return err
			}
		}
	}
	if restoredRoot := binding.NodeTasks[manifest.RootNode]; restoredRoot != 0 {
		binding.RootTaskID = restoredRoot
	}
	if len(manifest.ItemRoutes) == 0 {
		binding.DeferredPriorities = nil
	} else {
		taskTraceRouteLocalPriorities(binding, &manifest, beforeProtection, heldItems, retainPending)
		taskTraceRebaseReviewedMoves(&manifest, resolutions, snapshots)
		for i := range snapshots {
			taskTraceProjectItemRoutes(&snapshots[i], &manifest)
		}
		taskTraceProjectItemRoutes(&local, &manifest)
	}
	views := slices.Clone(snapshots)
	restricted := taskTraceTeamFilterPrivateItems(views, &manifest, actor)
	if err := restricted.apply(s, binding, beforeProtection, excluded); err != nil {
		return fmt.Errorf("update shared attachment visibility: %w", err)
	}
	heldFiles := taskTraceRestrictedFiles{}
	missingFiles, err := taskTraceTeamMissingAttachments(s, binding, heldFiles)
	if err != nil {
		return err
	}
	if err := taskTraceTeamEnsureAttachments(s, a, binding, views, excluded); err != nil {
		return fmt.Errorf("import shared attachments: %w", err)
	}
	commentViews := taskTraceTeamResumeSuspendedDeletes(views, binding, &manifest, excluded)
	latestCommentEvents := taskTraceTeamLatestCommentEventSnapshot(commentViews, binding, previousLocal)
	eventsByNode := taskTraceTeamTaskMap(latestCommentEvents)
	allByNode := map[string][]struct {
		actor string
		task  TaskTraceTeamTask
	}{}
	for _, snapshot := range views {
		for _, task := range snapshot.Tasks {
			allByNode[task.NodeID] = append(allByNode[task.NodeID], struct {
				actor string
				task  TaskTraceTeamTask
			}{snapshot.Actor, task})
		}
	}
	mergedBase := taskTraceTeamCopyBase(manifest.Base)
	orders, err := taskTraceLoadOrderChanges(s, binding.ShareID)
	if err != nil {
		return err
	}
	ownLists := taskTraceTeamTaskMap(beforeProtection)
	conflicts := []TaskTraceTeamConflict{}
	compared := map[string][]string{}
	unresolvedBases := map[string]map[string]string{}
	for node, taskID := range binding.NodeTasks {
		if taskTraceTeamTaskDeleted(binding, node) || excluded[node] {
			continue
		}
		if !taskTraceTeamCan(&manifest, node, "", actor, false) {
			continue
		}
		rows := allByNode[node]
		if len(rows) == 0 {
			continue
		}
		base := mergedBase[node]
		localTask, hasLocalTask := taskTraceTeamTaskMap(local)[node]
		for key, resolution := range resolutions {
			if resolution.NodeID != node || binding.ResolutionAcks[key] != resolution.ID {
				continue
			}
			if taskTraceTeamAcceptResolution(&manifest, &base, key, resolution, observedSnapshots) {
				manifestBaseChanged = true
			}
		}
		stored, err := GetTaskByIDSimple(s, taskID)
		if err != nil {
			return err
		}
		if !base.CompletionKnown {
			previous := binding.Base[node]
			if previous.CompletionKnown {
				base.PercentDone = previous.PercentDone
			} else {
				base.PercentDone = stored.PercentDone
			}
		}
		base.Outstanding = taskTraceRetainOutstandingListCompletion(base.Outstanding, binding.Base[node].Outstanding)
		title, description, status := base.Title, base.Description, base.Status
		percentDone := base.PercentDone
		fields := []string{"title", "description", "status", "percent_done"}
		outstandingItems, outstandingOrder := taskTraceTeamOutstandingItems(base.Outstanding)
		localOutstandingConflicts := map[string]string{}
		outstandingIDs := map[string]bool{}
		for id := range outstandingItems {
			outstandingIDs[id] = true
		}
		for _, row := range rows {
			items, order := taskTraceTeamOutstandingItems(row.task.Outstanding)
			for _, id := range order {
				if !outstandingIDs[id] {
					outstandingOrder = append(outstandingOrder, id)
					outstandingIDs[id] = true
				}
			}
			for id := range items {
				outstandingIDs[id] = true
			}
		}
		for id := range outstandingIDs {
			fields = append(fields, "outstanding:"+id)
		}
		sort.Strings(fields[4:])
		for _, field := range fields {
			key := node + ":" + field
			required := ""
			if resolution, ok := resolutions[key]; ok {
				required = resolution.ID
			}
			var mergedText taskTraceMergedText
			value, options, conflict := mergedText.findMergeField(snapshots, &manifest, node, field, taskTraceTeamBaseValue(base, field), required, localTask)
			if conflict {
				if hasLocalTask {
					if unresolvedBases[node] == nil {
						unresolvedBases[node] = map[string]string{}
					}
					unresolvedBases[node][field] = taskTraceTeamCanonicalFieldValue(localTask, field, taskTraceTeamBaseValue(local.Base[node], field))
				}
				if !strings.HasPrefix(field, "outstanding:") || taskTraceTeamCan(&manifest, node, strings.TrimPrefix(field, "outstanding:"), actor, false) {
					id := taskTraceTeamConflictID(binding.ShareID, node, field, value, options)
					compared[id] = taskTraceTeamComparedVersions(snapshots, node, field, taskTraceTeamBaseValue(base, field), required)
					conflicts = append(conflicts, TaskTraceTeamConflict{ID: id, ShareID: binding.ShareID, NodeID: node, TaskID: taskID, TaskTitle: stored.Title, Field: field, Base: value, Options: options})
				}
				if hasLocalTask && strings.HasPrefix(field, "outstanding:") {
					id := strings.TrimPrefix(field, "outstanding:")
					localOutstandingConflicts[id] = taskTraceTeamCanonicalFieldValue(localTask, field, taskTraceTeamFieldValue(localTask, field))
				}
				continue
			}
			accepted := taskTraceTeamCanonicalFieldValue(TaskTraceTeamTask{Attachments: taskTraceTeamAllAttachments(rows)}, field, value)
			if taskTraceTeamRememberAcceptedField(&manifest, observedSnapshots, node, field, accepted) {
				manifestBaseChanged = true
			}
			if mergedText.rememberParagraphDeltas(&manifest, snapshots, node, field, required, accepted) {
				manifestBaseChanged = true
			}
			switch field {
			case "percent_done":
				percentDone, _ = strconv.ParseFloat(value, 64)
			case "title":
				title = value
			case "description":
				description = value
			case "status":
				status = TaskStatus(value)
			default:
				if strings.HasPrefix(field, "outstanding:") {
					id := strings.TrimPrefix(field, "outstanding:")
					if value == "" {
						delete(outstandingItems, id)
					} else {
						outstandingItems[id] = value
					}
				}
			}
		}
		outstandingOrder, heldOrder, err := orders.merge(s, &manifest, node, actor, outstandingOrder, outstandingItems,
			ownLists[node].Outstanding, beforeProtection.Base[node].Outstanding)
		if err != nil {
			return err
		}
		pendingEdit = pendingEdit || heldOrder
		outstanding := taskTraceTeamOutstandingHTML(outstandingItems, outstandingOrder)
		localPriorities := taskTraceTeamRememberedOutstandingPriorities(binding, node)
		if hasLocalTask {
			for id, value := range taskTraceTeamOutstandingPriorities(localTask.Outstanding) {
				localPriorities[id] = value
			}
		}
		attachments := taskTraceTeamAllAttachments(rows)
		canonicalDescription := taskTraceTeamCanonicalHTML(description, attachments)
		canonicalOutstanding := taskTraceTeamCanonicalHTML(outstanding, attachments)
		// Visibility affects only this member's local list, never the shared
		// merge baseline. Otherwise a restricted reader deletes others' items.
		visibleItems, visibleOrder := taskTraceTeamOutstandingItems(canonicalOutstanding)
		// A conflict is not a deletion. Keep this member's saved version visible
		// until a choice is made, without publishing it as the shared baseline.
		for id, value := range localOutstandingConflicts {
			if value == "" {
				delete(visibleItems, id)
			} else {
				visibleItems[id] = value
			}
		}
		if len(localOutstandingConflicts) > 0 {
			visibleOrder = outstandingOrder
		}
		for id := range visibleItems {
			if !taskTraceTeamCan(&manifest, node, id, actor, false) {
				delete(visibleItems, id)
			}
		}
		visibleList := taskTraceTeamOutstandingHTML(visibleItems, visibleOrder)
		comments := eventsByNode[node].Comments
		replacements := taskTraceTeamLocalReplacements(taskID, localTask.Attachments)
		archive := taskTraceProgressArchive{}
		for cause, parents := range ownLists[node].ProgressArchive {
			archive[cause] = parents
		}
		for _, row := range rows {
			if len(row.task.ProgressArchive) == 0 || !taskTraceTeamCan(&manifest, node, "", row.actor, true) {
				continue
			}
			for cause, parents := range row.task.ProgressArchive {
				archive[cause] = append(archive[cause], parents...)
			}
		}
		visible := TaskTraceTeamTask{
			NodeID:          node,
			Description:     canonicalDescription,
			Outstanding:     visibleList,
			Comments:        comments,
			Attachments:     attachments,
			ProgressArchive: archive,
		}
		if err := heldFiles.restoreVisible(s, binding, visible, restricted); err != nil {
			return fmt.Errorf("restore visible shared attachment: %w", err)
		}
		if err := taskTraceTeamRepairAttachments(s, a, binding, visible, missingFiles[node], replacements); err != nil {
			return fmt.Errorf("restore referenced attachment: %w", err)
		}
		description = taskTraceTeamRewriteAttachments(canonicalDescription, taskID, attachments, binding)
		outstanding = taskTraceTeamRewriteAttachments(visibleList, taskID, attachments, binding)
		if held := heldItems[node]; held != nil {
			outstanding = taskTraceOverlayItems(outstanding, held.local)
		}
		outstanding = taskTraceTeamApplyOutstandingPriorities(outstanding, localPriorities)
		if status == "" {
			if base.Done {
				status = TaskStatusDone
			} else {
				status = TaskStatusTodo
			}
		}
		done := status == TaskStatusDone
		merged := TaskTraceTeamBase{Title: title, Description: canonicalDescription, Done: done, Status: status, PercentDone: percentDone, CompletionKnown: true, Outstanding: canonicalOutstanding}
		// Preserve this device's unresolved fields and their original baselines.
		// Publishing the shared version locally would silently withdraw this edit
		// and make the next sync appear to have resolved the conflict.
		for field := range unresolvedBases[node] {
			switch field {
			case "title":
				title = stored.Title
			case "description":
				description = stored.Description
			case "status":
				status, done = stored.Status, stored.Done
			case "percent_done":
				percentDone = stored.PercentDone
			}
		}
		if stored.Title != title || stored.Description != description || stored.Done != done || stored.Status != status || stored.PercentDone != percentDone {
			if err := taskTraceTeamApplyTaskFields(s, a, taskID, title, description, done, status, percentDone); err != nil {
				return err
			}
		}
		// This is deliberately idempotent: it also removes empty/duplicate list
		// comments left by older builds without producing another edit record.
		if err := taskTraceTeamUpsertOutstanding(s, a, taskID, outstanding); err != nil {
			return err
		}
		projection := taskTraceTeamCommentProjection{manifest: &manifest, replacements: replacements, revertedTimes: revertedTimes[node]}
		if err := taskTraceTeamMergeComments(s, a, binding, node, actor, taskID, comments, projection); err != nil {
			return fmt.Errorf("merge shared comments: %w", err)
		}
		if err := taskTraceMergeProgressArchive(s, taskID, archive, comments); err != nil {
			return fmt.Errorf("merge daily revision history: %w", err)
		}
		if previous, exists := manifest.Base[node]; !exists || previous != merged {
			manifestBaseChanged = true
		}
		taskTraceRememberItemRemovals(&manifest, node, merged.Outstanding)
		for _, id := range localTask.RemovedItems {
			if _, unresolved := unresolvedBases[node]["outstanding:"+id]; unresolved {
				continue
			}
			if err := taskTraceDropRemovalCheckpoint(s, taskTraceRemovalCheckpoint(binding.ShareID, node, id)); err != nil {
				return err
			}
		}
		mergedBase[node] = merged
	}
	if taskTraceAcknowledgeRoutedEdits(&manifest, observedSnapshots, mergedBase, unresolvedBases, excluded) {
		manifestBaseChanged = true
	}
	previousBase := binding.Base
	binding.Base = taskTraceTeamCopyBase(mergedBase)
	for node, list := range heldItems {
		base := binding.Base[node]
		base.Outstanding = taskTraceOverlayItems(base.Outstanding, list.baseline)
		binding.Base[node] = base
	}
	for node := range suspended {
		retainPending[node] = true
	}
	for node := range retainPending {
		// Do not rebase an unsent edit over changes this copy could not import.
		if base, ok := previousBase[node]; ok {
			binding.Base[node] = base
		} else {
			delete(binding.Base, node)
		}
	}
	for node, fields := range unresolvedBases {
		base := binding.Base[node]
		for field, value := range fields {
			// Keep the edit's original baseline as well; otherwise the next poll
			// would misinterpret it as a new edit and silently settle the conflict.
			taskTraceTeamSetBaseValue(&base, field, value)
		}
		binding.Base[node] = base
	}
	if manifestBaseChanged {
		manifest.Base = taskTraceTeamCopyBase(mergedBase)
		manifest.Updated = time.Now().UTC()
		if err := taskTraceTeamWriteManifest(manifestPath, &manifest); err != nil {
			return err
		}
	}
	binding.ConflictVersions = compared
	binding.Conflicts = conflicts
	binding.LastSync = time.Now().UTC()
	binding.LastError = ""
	if pendingEdit {
		binding.LastError = "写入权限已变更，未同步的修改已保留在本机，恢复写入权限后将继续同步。" //nolint:gosmopolitan // Shown directly in the TaskTrace UI.
	} else if pendingRemoved {
		binding.LastError = "移除的任务还有未同步改动，请恢复共享任务的写入权限后重试。" //nolint:gosmopolitan // This status is shown directly in the TaskTrace UI.
	}
	if deferredNodes > 0 {
		binding.LastError += fmt.Sprintf("有 %d 个子任务在本机超过 %d 层，暂未导入。请调整父任务位置后重新同步。", deferredNodes, MaxTaskHierarchyDepth) //nolint:gosmopolitan // Local sync status.
	}
	// Rebuild after merging. The next sync must compare against the state the user
	// now sees, otherwise a collaborator's imported change is reported as our own.
	final, err := taskTraceTeamBuildSnapshotFrom(s, binding, actor, state.DeviceID, previousLocal)
	if err != nil {
		return err
	}
	for node := range retainPending {
		if !suspended[node] {
			pruned[node] = true
		}
	}
	if len(pruned) != 0 {
		final = *taskTraceKeepRemoteViewRows(pruned, &final, &local)
	}
	heldItems.protect(&final, &manifest)
	// A skipped node never imported the new comments. Reconciling against
	// them would announce a deletion on behalf of a reader who never saw them.
	latestCommentEvents.Tasks = slices.DeleteFunc(latestCommentEvents.Tasks, func(task TaskTraceTeamTask) bool {
		return excluded[task.NodeID]
	})
	taskTraceTeamReconcileCommentEvents(&final, &latestCommentEvents, time.Now().UTC(), false)
	taskTraceTeamKeepSuspendedDeletes(&final, &local, &manifest, suspended)
	taskTraceTeamProtectAttachments(&final, &manifest, &local, views...)
	if err := taskTraceTeamPublishSnapshot(binding, final, &manifest); err != nil {
		return err
	}
	if err := removed.prunePublished(s, state, binding, final, retainPending); err != nil {
		return err
	}
	if err := taskTraceFinishItemMoves(s, moves, excluded); err != nil {
		return err
	}
	// Publish only after all task and attachment writes succeeded, immediately
	// before persisting delivery receipts in the existing recovery journal.
	var journal taskTraceTeamSyncJournal
	if err := taskTraceTeamReadJSON(taskTraceTeamJournalPath(checkpoint.ID), &journal); err != nil {
		return err
	}
	if localChanged || len(binding.PendingNotices) != 0 {
		changes := binding.noticeChanges(previousLocal, local, actor)
		journal.DeliveredNotices = taskTraceTeamPublishNotices(s, binding, &manifest, state.DeviceID, actor, changes, final, suspended, journal.DeliveredNotices)
		// A recovered child is already part of the published baseline. Its
		// first comments will not appear in the diff again, so retain the
		// actual failed recipients independently of the database rollback.
		journal.Before.PendingNotices = binding.PendingNotices
	}
	binding.LastSnapshotHash = taskTraceTeamSnapshotHash(final)
	binding.consumeImportedNotices(final, excluded)
	if err := taskTraceTeamFinishSync(s, checkpoint, binding, final, excluded, &journal); err != nil {
		return err
	}
	state.trackImportedNotices(binding, local, final, excluded)
	return nil
}

func taskTraceTeamUpdateMembersLocked(s *xorm.Session, a web.Auth, state taskTraceTeamState, binding *TaskTraceTeamBinding, requested []string, actor string) (*TaskTraceTeamStatus, error) {
	// Windows permissions have already been prepared outside taskTraceTeamMu.
	resolvedMembers := requested
	members := taskTraceTeamNormalizeMembers(resolvedMembers, actor)
	if len(members) < 2 {
		return nil, errors.New("at least one other team member is required")
	}
	release, err := taskTraceTeamAcquireShareLock(binding)
	if err != nil {
		return nil, err
	}
	defer release()
	manifestPath := filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "manifest.json")
	var manifest TaskTraceTeamManifest
	if err := taskTraceTeamReadManagementManifest(binding, actor, &manifest); err != nil {
		return nil, err
	}
	if !taskTraceTeamMembersEqual(manifest.Owner, actor) {
		return nil, ErrGenericForbidden{}
	}
	for _, permissions := range manifest.Permissions {
		for _, permission := range permissions {
			if permission.Assignee && !taskTraceTeamContainsMember(members, permission.Username) {
				return nil, fmt.Errorf("请先取消 %s 的受理人身份，再从协作成员中移除", permission.Username)
			}
		}
	}
	manifest.Members = members
	for key, permissions := range manifest.Permissions {
		manifest.Permissions[key] = taskTraceTeamNormalizePermissions(members, taskTraceTeamPermissionOwner(permissions, manifest.Owner), taskTraceTeamPermissionAssignees(permissions), permissions)
	}
	manifest.Updated = time.Now().UTC()
	if err := taskTraceTeamWriteManifest(manifestPath, &manifest); err != nil {
		return nil, err
	}
	binding.Members = members
	if err := taskTraceTeamPublishLink(binding, actor, state.Bindings); err != nil {
		return nil, err
	}
	if err := taskTraceTeamSaveState(state); err != nil {
		return nil, err
	}
	status, err := taskTraceTeamStatusLockedFast(s, a, state)
	return &status, err
}

func TaskTraceTeamShare(s *xorm.Session, a web.Auth, request TaskTraceTeamShareRequest) (*TaskTraceTeamStatus, error) {
	// A Windows UAC prompt must not block background collaboration sync or other
	// task saves. Authorize and prepare access before entering the state lock;
	// the normal checks below run again against the latest state before writing.
	resolved, err := taskTraceTeamPrepareShareMembers(s, a, request)
	if err != nil {
		return nil, err
	}
	request.Members = resolved
	taskTraceTeamMu.Lock()
	defer taskTraceTeamMu.Unlock()
	if !taskTraceTeamEnabled() {
		return nil, errors.New("TaskTrace team sync is unavailable")
	}
	u, err := user.GetFromAuth(a)
	if err != nil {
		return nil, err
	}
	can, err := (&Task{ID: request.TaskID}).CanWrite(s, a)
	if err != nil || !can {
		if err != nil {
			return nil, err
		}
		return nil, ErrGenericForbidden{}
	}
	state, err := taskTraceTeamLoadState()
	if err != nil {
		return nil, err
	}
	for index := range state.Bindings {
		existing := &state.Bindings[index]
		if existing.RootTaskID != request.TaskID {
			continue
		}
		if !strings.EqualFold(existing.Owner, u.Username) {
			return nil, ErrGenericForbidden{}
		}
		return taskTraceTeamUpdateMembersLocked(s, a, state, existing, request.Members, u.Username)
	}
	existing, err := taskTraceTeamLocalBinding(s, &state, request.TaskID)
	if err != nil {
		return nil, err
	}
	if existing != nil && !taskTraceTeamMembersEqual(existing.Owner, u.Username) {
		return nil, ErrGenericForbidden{}
	}
	root := taskTraceTeamRoot()
	grantedMembers := request.Members
	members := taskTraceTeamNormalizeMembers(grantedMembers, u.Username)
	if len(members) < 2 {
		return nil, errors.New("at least one other team member is required")
	}
	secret, err := taskTraceTeamRandomSecret()
	if err != nil {
		return nil, err
	}
	shareID := uuid.NewString()
	binding := TaskTraceTeamBinding{ShareID: shareID, Repository: root, Secret: secret, Owner: u.Username, Members: members, RootTaskID: request.TaskID, NodeTasks: map[string]int64{}, Base: map[string]TaskTraceTeamBase{}, ResolutionAcks: map[string]string{}, LocalAttachments: map[string]int64{}, Notify: true}
	snapshot, err := taskTraceTeamBuildSnapshot(s, &binding, u.Username, state.DeviceID)
	if err != nil {
		return nil, err
	}
	if len(snapshot.Tasks) == 0 {
		return nil, errors.New("task subtree is empty")
	}
	manifest := TaskTraceTeamManifest{Schema: taskTraceTeamSchema, ShareID: shareID, RootNode: snapshot.Tasks[0].NodeID, Owner: u.Username, Members: members, Permissions: map[string][]TaskTraceTeamMemberPermission{}, Base: taskTraceTeamBaseFromSnapshot(snapshot), TokenHash: taskTraceTeamTokenHash(secret), Created: time.Now().UTC(), Updated: time.Now().UTC()}
	if _, err := taskTraceTeamReconcileManifestPermissions(s, &binding, &manifest, snapshot, u.Username); err != nil {
		return nil, err
	}
	if err := taskTraceTeamWriteManifest(filepath.Join(taskTraceTeamShareDir(root, shareID), "manifest.json"), &manifest); err != nil {
		return nil, err
	}
	if err := taskTraceTeamPublishLink(&binding, u.Username, state.Bindings); err != nil {
		return nil, err
	}
	if err := taskTraceTeamWriteSnapshot(&binding, snapshot); err != nil {
		return nil, err
	}
	binding.Base = taskTraceTeamCopyBase(manifest.Base)
	binding.LastSnapshotHash = taskTraceTeamSnapshotHash(snapshot)
	binding.rememberDuplicateAttachments(snapshot)
	binding.LastSync = time.Now().UTC()
	if task, err := GetTaskByIDSimple(s, request.TaskID); err == nil {
		binding.ProjectID = task.ProjectID
	}
	state.Bindings = append(state.Bindings, binding)
	if err := taskTraceTeamSaveState(state); err != nil {
		return nil, err
	}
	status, err := taskTraceTeamStatusLockedFast(s, a, state)
	return &status, err
}

var ErrTaskTraceTeamImportCommit = errors.New("save imported team task")

func TaskTraceTeamImport(s *xorm.Session, a web.Auth, request TaskTraceTeamImportRequest) (*TaskTraceTeamStatus, error) {
	taskTraceTeamMu.Lock()
	defer taskTraceTeamMu.Unlock()

	// Finish an HTTP import before another sync can inspect the new mapping.
	// Internal callers that supplied a transaction retain ownership of it.
	own := !s.IsInTx()
	status, err := taskTraceTeamImportLocked(s, a, request)
	if err != nil || !own {
		return status, err
	}
	if err := s.Commit(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrTaskTraceTeamImportCommit, err)
	}
	return status, nil
}

func taskTraceTeamImportLocked(s *xorm.Session, a web.Auth, request TaskTraceTeamImportRequest) (*TaskTraceTeamStatus, error) {
	if !taskTraceTeamEnabled() {
		return nil, errors.New("TaskTrace team sync is unavailable")
	}
	if request.ProjectID <= 0 {
		return nil, errors.New("a target project is required")
	}
	u, err := user.GetFromAuth(a)
	if err != nil {
		return nil, err
	}
	checkTarget := func() error {
		can, err := (&Project{ID: request.ProjectID}).CanWrite(s, a)
		if err != nil {
			return err
		}
		if !can {
			return ErrGenericForbidden{}
		}
		return nil
	}
	if err := checkTarget(); err != nil {
		return nil, err
	}
	link, err := taskTraceTeamDecodeLink(request.Link)
	if err != nil {
		return nil, err
	}
	repository, manifest, err := taskTraceTeamReadLinkedManifest(link, "")
	if err != nil {
		return nil, err
	}
	if manifest.ShareID != link.ShareID || manifest.TokenHash != taskTraceTeamTokenHash(link.Secret) {
		return nil, errors.New("the task link is invalid or has been revoked")
	}
	isMember := false
	for _, member := range manifest.Members {
		if taskTraceTeamMembersEqual(member, u.Username) {
			isMember = true
			break
		}
	}
	if !isMember {
		return nil, fmt.Errorf("当前 Windows 用户 %q 不在任务共享成员列表中（%s）", u.Username, strings.Join(manifest.Members, "、"))
	}
	state, err := taskTraceTeamLoadState()
	if err != nil {
		return nil, err
	}
	// Never wait on another device while holding SQLite's writer. Cover both
	// a new import and a reconnect with the same share lock, including the
	// first snapshot read. A link can be revoked while we wait.
	guard := TaskTraceTeamBinding{Repository: repository, ShareID: link.ShareID, Secret: link.Secret}
	release, err := taskTraceTeamAcquireShareLock(&guard)
	if err != nil {
		return nil, err
	}
	defer release()
	manifest = TaskTraceTeamManifest{}
	if err := taskTraceTeamReadBindingManifest(&guard, u.Username, &manifest); err != nil {
		return nil, err
	}
	// The HTTP preflight has no transaction. Internal callers may already
	// be creating the target project inside their own transaction.
	if !s.IsInTx() {
		if err := s.Begin(); err != nil {
			return nil, err
		}
	}
	if err := db.ReserveWrite(s); err != nil {
		return nil, fmt.Errorf("reserve local collaboration import: %w", err)
	}
	if err := checkTarget(); err != nil {
		return nil, err
	}
	if existing := taskTraceTeamFindBinding(&state, link.ShareID); existing != nil {
		return taskTraceTeamReconnectBinding(s, a, &state, existing, repository, link, manifest, u.Username)
	}
	binding := TaskTraceTeamBinding{
		ShareID:          link.ShareID,
		Repository:       repository,
		ShareLink:        taskTraceTeamEncodeLinkPaths(link.Repository, link.Repositories, link.ShareID, link.Secret),
		Secret:           link.Secret,
		Owner:            manifest.Owner,
		Members:          manifest.Members,
		ProjectID:        request.ProjectID,
		NodeTasks:        map[string]int64{},
		Base:             map[string]TaskTraceTeamBase{},
		ResolutionAcks:   map[string]string{},
		LocalAttachments: map[string]int64{},
		Notify:           true,
	}
	if err := taskTracePrepareImportedTree(s, a, &binding, &manifest, u.Username, state.DeviceID); err != nil {
		return nil, err
	}
	state.Bindings = append(state.Bindings, binding)
	importedBinding := &state.Bindings[len(state.Bindings)-1]
	if err := taskTraceTeamMergeBinding(s, a, &state, importedBinding, u.Username); err != nil {
		return nil, err
	}
	if err := taskTraceTeamSaveState(state); err != nil {
		return nil, err
	}
	status, err := taskTraceTeamStatusLockedFast(s, a, state)
	return &status, err
}

func taskTracePrepareImportedTree(s *xorm.Session, a web.Auth, binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, actor, device string) error {
	snapshots, err := taskTraceTeamReadSnapshots(binding)
	if err != nil {
		return fmt.Errorf("read team task: %w", err)
	}
	snapshots = taskTraceTeamLatestActorSnapshots(snapshots)
	if len(snapshots) == 0 {
		return errors.New("the shared task has no data")
	}
	snapshots, err = taskTraceTeamApplyTaskStates(s, a, binding, manifest, snapshots, actor)
	if err != nil {
		return err
	}
	if taskTraceTeamTaskDeleted(binding, manifest.RootNode) {
		return errors.New("the shared task was deleted; ask its owner to restore it before importing")
	}
	if !taskTraceTeamCan(manifest, manifest.RootNode, "", actor, false) {
		return ErrGenericForbidden{}
	}
	if _, err := taskTraceTeamCreateMissingTasks(s, a, binding, snapshots, taskTraceTeamUnreadable(manifest, actor, snapshots)); err != nil {
		return err
	}
	binding.RootTaskID = binding.NodeTasks[manifest.RootNode]
	if binding.RootTaskID == 0 {
		return errors.New("the shared task root is missing")
	}
	root, err := GetTaskByIDSimple(s, binding.RootTaskID)
	if err != nil {
		return err
	}
	if root.UID == "" {
		return errors.New("new shared task has no local identifier")
	}
	binding.PendingRootUID = root.UID
	// These newly created local tasks have not imported comments/outstanding
	// items yet. Acknowledging the remote baseline here would turn their empty
	// lists into deliberate deletions when the importing member has write access.
	initial, err := taskTraceTeamBuildSnapshot(s, binding, actor, device)
	if err != nil {
		return err
	}
	binding.Base = taskTraceTeamBaseFromSnapshot(initial)
	return nil
}

func TaskTraceTeamSync(s *xorm.Session, a web.Auth, compact ...bool) (*TaskTraceTeamStatus, error) {
	taskTraceTeamMu.Lock()
	defer taskTraceTeamMu.Unlock()
	state, err := taskTraceSyncBindings(s, a, nil)
	if err != nil {
		return nil, err
	}
	return taskTraceSyncStatus(s, a, state, len(compact) > 0 && compact[0])
}

func taskTraceSyncBindings(s *xorm.Session, a web.Auth, pass *taskTraceSyncPass) (taskTraceTeamState, error) {
	if !taskTraceTeamEnabled() {
		return taskTraceTeamState{}, errors.New("TaskTrace team sync is unavailable")
	}
	u, err := user.GetFromAuth(a)
	if err != nil {
		return taskTraceTeamState{}, err
	}
	state, err := taskTraceTeamLoadState()
	if err != nil {
		return taskTraceTeamState{}, err
	}
	var mergeStarted, changed bool
	for i := range state.Bindings {
		binding := &state.Bindings[i]
		if pass != nil && pass.selected != nil && !pass.selected[binding.ShareID] {
			continue
		}
		release, lockErr := pass.acquire(s, binding, mergeStarted)
		if lockErr != nil {
			binding.LastError = lockErr.Error()
			changed = true
			continue
		}
		if release == nil {
			continue
		}
		changed = true
		backupBytes, cloneErr := json.Marshal(binding)
		if cloneErr != nil {
			release()
			return taskTraceTeamState{}, cloneErr
		}
		var backup TaskTraceTeamBinding
		if cloneErr = json.Unmarshal(backupBytes, &backup); cloneErr != nil {
			release()
			return taskTraceTeamState{}, cloneErr
		}
		savepoint := fmt.Sprintf("tasktrace_team_sync_%d", i)
		eventCheckpoint := events.PendingCheckpoint(s)
		if _, err := s.Exec("SAVEPOINT " + savepoint); err != nil {
			release()
			return taskTraceTeamState{}, fmt.Errorf("start team task synchronization: %w", err)
		}
		mergeStarted = true
		mergeErr := taskTraceTeamMergeBinding(s, a, &state, binding, u.Username)
		release()
		if mergeErr != nil {
			if _, rollbackErr := s.Exec("ROLLBACK TO SAVEPOINT " + savepoint); rollbackErr != nil {
				return taskTraceTeamState{}, fmt.Errorf("rollback failed team task synchronization: %w", rollbackErr)
			}
			events.RollbackPendingTo(s, eventCheckpoint)
			if _, releaseErr := s.Exec("RELEASE SAVEPOINT " + savepoint); releaseErr != nil {
				return taskTraceTeamState{}, fmt.Errorf("release failed team task synchronization: %w", releaseErr)
			}
			*binding = backup
			binding.LastError = mergeErr.Error()
			continue
		}
		if _, err := s.Exec("RELEASE SAVEPOINT " + savepoint); err != nil {
			return taskTraceTeamState{}, fmt.Errorf("finish team task synchronization: %w", err)
		}
	}
	if changed || pass == nil || len(pass.waiting) == 0 {
		if err := taskTraceTeamSaveState(state); err != nil {
			return taskTraceTeamState{}, err
		}
	}
	return state, nil
}

func taskTraceSyncStatus(s *xorm.Session, a web.Auth, state taskTraceTeamState, compact bool) (*TaskTraceTeamStatus, error) {
	if compact {
		status := &TaskTraceTeamStatus{Enabled: true, Bindings: make([]TaskTraceTeamBindingStatus, 0, len(state.Bindings))}
		for _, binding := range state.Bindings {
			conflicts := make([]TaskTraceTeamConflict, len(binding.Conflicts))
			for i, conflict := range binding.Conflicts {
				conflicts[i].ID = conflict.ID
			}
			title := ""
			if binding.LastError != "" {
				if task, err := GetTaskByIDSimple(s, binding.RootTaskID); err == nil && task.TaskTraceHiddenBy != taskTraceAccessHidden {
					title = task.Title
				}
			}
			status.Bindings = append(status.Bindings, TaskTraceTeamBindingStatus{
				RootTaskID: binding.RootTaskID, RootTaskTitle: title, LastError: binding.LastError, Conflicts: conflicts,
			})
		}
		return status, nil
	}
	status, err := taskTraceTeamStatusLockedFast(s, a, state)
	return &status, err
}

func TaskTraceTeamConfigure(s *xorm.Session, a web.Auth, request TaskTraceTeamConfigureRequest) (*TaskTraceTeamStatus, error) {
	taskTraceTeamMu.Lock()
	defer taskTraceTeamMu.Unlock()
	state, err := taskTraceTeamLoadState()
	if err != nil {
		return nil, err
	}
	binding := taskTraceTeamFindBinding(&state, request.ShareID)
	if binding == nil {
		return nil, errors.New("team task not found")
	}
	can, err := (&Task{ID: binding.RootTaskID}).CanWrite(s, a)
	if err != nil || !can {
		if err != nil {
			return nil, err
		}
		return nil, ErrGenericForbidden{}
	}
	binding.Notify = request.Notify
	if err := taskTraceTeamSaveState(state); err != nil {
		return nil, err
	}
	status, err := taskTraceTeamStatusLockedFast(s, a, state)
	return &status, err
}

// Check the whole batch against the current manifest while holding the share
// lock. A stale dialog must not resolve even the first field of a mixed batch.
func taskTraceTeamPlanResolutions(binding *TaskTraceTeamBinding, manifest *TaskTraceTeamManifest, actor string, records map[string]taskTraceTeamResolutionRecord, choices []TaskTraceTeamResolution) ([]taskTraceTeamResolutionRecord, error) {
	values := make(map[string]TaskTraceTeamResolution, len(choices))
	for _, choice := range choices {
		values[choice.ConflictID] = choice
	}
	remaining := []TaskTraceTeamConflict{}
	planned := make([]taskTraceTeamResolutionRecord, 0, len(choices))
	for _, conflict := range binding.Conflicts {
		choice, ok := values[conflict.ID]
		if !ok {
			remaining = append(remaining, conflict)
			continue
		}
		node := conflict.NodeID
		item := ""
		if id, ok := strings.CutPrefix(conflict.Field, "outstanding:"); ok {
			if id == "" {
				return nil, errors.New("invalid outstanding conflict")
			}
			item = id
		}
		if !taskTraceTeamCan(manifest, node, "", actor, false) || !taskTraceTeamCan(manifest, node, item, actor, true) {
			return nil, ErrGenericForbidden{}
		}
		id := binding.NodeTasks[node]
		key := node + ":" + conflict.Field
		if id == 0 || (conflict.TaskID != 0 && conflict.TaskID != id) || taskTraceTeamTaskDeleted(binding, node) ||
			(records[key].ID != "" && records[key].ID != binding.ResolutionAcks[key]) {
			return nil, errTaskTraceStaleResolution{}
		}
		value, err := conflict.resolveValue(choice)
		if err != nil {
			return nil, err
		}
		versions := binding.ConflictVersions[conflict.ID]
		if len(versions) == 0 && choice.ItemChoices != nil {
			return nil, errTaskTraceStaleResolution{}
		}
		if shared, exists := manifest.Base[node]; exists && len(versions) > 0 {
			current := taskTraceTeamCanonicalFieldValue(TaskTraceTeamTask{}, conflict.Field, taskTraceTeamBaseValue(shared, conflict.Field))
			if !slices.Contains(versions, taskTraceTeamVersion(current)) {
				return nil, errTaskTraceStaleResolution{}
			}
		}
		planned = append(planned, taskTraceTeamResolutionRecord{ID: uuid.NewString(), NodeID: node, Field: conflict.Field, Value: value, Updated: time.Now().UTC(), Compared: versions})
	}
	if len(planned) == 0 || len(planned) != len(choices) {
		return nil, errTaskTraceStaleResolution{}
	}
	binding.Conflicts = remaining
	return planned, nil
}

func TaskTraceTeamResolve(s *xorm.Session, a web.Auth, request TaskTraceTeamResolveRequest) (*TaskTraceTeamStatus, error) {
	taskTraceTeamMu.Lock()
	defer taskTraceTeamMu.Unlock()
	state, err := taskTraceTeamLoadState()
	if err != nil {
		return nil, err
	}
	binding := taskTraceTeamFindBinding(&state, request.ShareID)
	if binding == nil {
		return nil, errors.New("team task not found")
	}
	release, err := taskTraceTeamAcquireShareLock(binding)
	if err != nil {
		return nil, err
	}
	defer release()
	u, err := user.GetFromAuth(a)
	if err != nil {
		return nil, err
	}
	var manifest TaskTraceTeamManifest
	if err := taskTraceTeamReadBindingManifest(binding, u.Username, &manifest); err != nil {
		return nil, err
	}
	records, err := taskTraceTeamReadResolutions(binding)
	if err != nil {
		return nil, err
	}
	// Planning removes selected rows and snapshot construction discovers children
	// and attachments. Keep the pre-review binding intact for transaction recovery.
	review := *binding
	review.NodeTasks = maps.Clone(binding.NodeTasks)
	review.LocalAttachments = maps.Clone(binding.LocalAttachments)
	planned, err := taskTraceTeamPlanResolutions(&review, &manifest, u.Username, records, request.Resolutions)
	if err != nil {
		return nil, err
	}
	live, err := taskTraceTeamReadSnapshots(binding)
	if err != nil {
		return nil, err
	}
	if !s.IsInTx() {
		if err := s.Begin(); err != nil {
			return nil, err
		}
	}
	if err := db.ReserveWrite(s); err != nil {
		return nil, fmt.Errorf("reserve local conflict resolution: %w", err)
	}
	var baseline *TaskTraceTeamSnapshot
	for i := range live {
		if taskTraceReconnectIdentity(&live[i], binding, u.Username, binding.writerDevice(state.DeviceID)) &&
			binding.LastSnapshotHash != "" && taskTraceTeamSnapshotHash(live[i]) == binding.LastSnapshotHash {
			baseline = &live[i]
			break
		}
	}
	before, err := taskTraceTeamBuildSnapshotFrom(s, &review, u.Username, state.DeviceID, baseline)
	if err != nil {
		return nil, err
	}
	if err := taskTraceCheckReviewedVersions(&review, &manifest, binding.Conflicts, planned, before, live, records); err != nil {
		return nil, err
	}
	removed, err := taskTraceTeamRemovedLocalViews(s, binding)
	if err != nil {
		return nil, err
	}
	pruned := removed.prunedNodes()
	checkpoint, previous, _, err := taskTraceTeamBeginSync(s, binding, &manifest, u.Username, state.DeviceID, pruned, true)
	if err != nil {
		return nil, err
	}
	*binding = review
	if binding.ResolutionAcks == nil {
		binding.ResolutionAcks = map[string]string{}
	}
	binding.retireResolvedConflicts(records, previous, before, live, &manifest)
	for _, choice := range request.Resolutions {
		delete(binding.ConflictVersions, choice.ConflictID)
	}
	for _, record := range planned {
		key := record.NodeID + ":" + record.Field
		records[key] = record
		if err := taskTraceTeamApplyResolution(s, a, binding, record); err != nil {
			return nil, err
		}
		binding.ResolutionAcks[key] = record.ID
	}
	snapshot, err := taskTraceTeamBuildSnapshotFrom(s, binding, u.Username, state.DeviceID, previous)
	if err != nil {
		return nil, err
	}
	// Conflict resolution also replaces this device's entire snapshot.
	// Rebuilding from database rows alone would discard deletion events and
	// let an offline member bring withdrawn progress back on reconnect.
	raw := snapshot
	taskTraceTeamProtectSnapshotPermissions(&snapshot, previous, &manifest, u.Username)
	pending := map[string]bool{}
	taskTraceProtectPendingEdits(raw, snapshot, previous, &manifest, binding, pending)
	taskTraceHoldMovedEdits(raw, &manifest, pending)
	// Only regular synchronization commits item moves with both ACLs and
	// their new locations. Do not publish half a drag while resolving
	// an unrelated conflict on this share.
	moves, err := taskTracePlanItemMoves(s, binding, &manifest, raw, pending)
	if err != nil {
		return nil, err
	}
	for _, move := range moves {
		move.hold(pending)
	}
	heldItems := taskTraceIsolateHeldItems(raw, previous, binding, &manifest, pending, moves, nil)
	heldItems.protect(&snapshot, &manifest)
	if len(pending) > 0 {
		snapshot = *taskTraceKeepRemoteViewRows(pending, &snapshot, previous)
	}
	taskTraceTeamReconcileLocalCommentEvents(&snapshot, previous, time.Now().UTC())
	taskTraceTeamKeepSuspendedDeletes(&snapshot, previous, &manifest, nil)
	if err := taskTraceJournalNewChildren(checkpoint, binding, snapshot); err != nil {
		return nil, err
	}
	if err := taskTraceTeamWriteResolutions(binding, records); err != nil {
		return nil, err
	}
	// Write acknowledgements only after the decision is durable.
	changed := false
	for _, record := range planned {
		for key, value := range record.reviewedSources {
			if manifest.AcceptedFields == nil {
				manifest.AcceptedFields = map[string]string{}
			}
			manifest.AcceptedFields[key] = value
			changed = true
		}
	}
	if changed {
		path := filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "manifest.json")
		if err := taskTraceTeamWriteManifest(path, &manifest); err != nil {
			return nil, err
		}
	}
	taskTraceTeamProtectAttachments(&snapshot, &manifest, previous)
	if err := taskTraceTeamPublishSnapshot(binding, snapshot, &manifest); err != nil {
		return nil, err
	}
	changes := binding.noticeChanges(previous, snapshot, u.Username)
	published := snapshot
	if binding.Notify && (len(changes) != 0 || len(binding.PendingNotices) != 0) {
		// Resolution publishes the local snapshot without importing comments.
		// Check for withdrawals made while the review dialog was open.
		views := taskTraceTeamFilterSnapshotsPermissions(live, binding, &manifest)
		views = slices.DeleteFunc(views, func(view TaskTraceTeamSnapshot) bool {
			return view.DeviceID == snapshot.DeviceID && taskTraceTeamMembersEqual(view.Actor, snapshot.Actor)
		})
		published.Tasks = taskTraceTeamLatestCommentEventSnapshot(append(views, snapshot), binding, previous).Tasks
	}
	var journal taskTraceTeamSyncJournal
	if err := taskTraceTeamReadJSON(taskTraceTeamJournalPath(checkpoint.ID), &journal); err != nil {
		return nil, err
	}
	journal.DeliveredNotices = taskTraceTeamPublishNotices(s, binding, &manifest, state.DeviceID, u.Username, changes, published, nil, nil)
	journal.Before.PendingNotices = binding.PendingNotices
	binding.LastSnapshotHash = taskTraceTeamSnapshotHash(snapshot)
	if err := taskTraceTeamFinishSync(s, checkpoint, binding, snapshot, pruned, &journal); err != nil {
		return nil, err
	}
	if err := taskTraceTeamSaveState(state); err != nil {
		return nil, err
	}
	status, err := taskTraceTeamStatusLockedFast(s, a, state)
	return &status, err
}

func TaskTraceTeamNotificationsDelete(s *xorm.Session, a web.Auth, request TaskTraceTeamNotificationsDeleteRequest) (*TaskTraceTeamStatus, error) {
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
	// Use the exact snapshot returned to the caller. Collect each visible
	// route before deduplication, never rescan a directory for new arrivals.
	archived := []taskTraceNotificationHistoryRecord{}
	paths := []string{}
	alternates := map[string][]taskTraceTeamNoticeTarget{}
	status, err := taskTraceTeamStatusLockedWithAccessScan(s, a, state, false, func(notice TaskTraceTeamNotification, path string, visible bool) {
		if !selected.matches(notice) {
			return
		}
		if !visible {
			// Keep only the route to an overlapping event. Never archive
			// hidden content or remove the hidden inbox file.
			if taskTraceTeamEventNotice(notice.ID) {
				alternates[notice.ID] = append(alternates[notice.ID], taskTraceTeamNoticeTarget{ShareID: notice.ShareID, NodeID: notice.NodeID})
			}
			return
		}
		key := taskTraceTeamNotificationHistoryKey(notice.ShareID, notice.ID)
		archived = append(archived, taskTraceNotificationHistoryRecord{
			TaskTraceNotificationHistoryEntry: TaskTraceNotificationHistoryEntry{ID: key, Team: &notice},
			Origin:                            notice.origin,
		})
		if path != "" {
			paths = append(paths, path)
		}
	})
	if err != nil {
		return nil, err
	}
	// Persist history before removing any shared notification. Personal receipts
	// also let read-only members clear their own inbox and suppress old replays.
	archived = taskTraceTeamGroupArchived(archived)
	for i := range archived {
		archived[i].Alternates = append(archived[i].Alternates, alternates[archived[i].Team.ID]...)
	}
	if err := taskTraceArchiveNotifications(status.Username, archived); err != nil {
		return nil, err
	}
	for _, path := range paths {
		_ = os.Remove(path)
	}
	status.Notifications = slices.DeleteFunc(status.Notifications, selected.matches)
	return &status, nil
}

type taskTraceTeamNoticeComment struct {
	id   int64
	item string
}

// Build at most one marker index per task per request, even when a single
// offline batch produces many new notifications for that task.
type taskTraceTeamNoticeIndex map[int64]map[string]taskTraceTeamNoticeComment

func (index taskTraceTeamNoticeIndex) resolve(s *xorm.Session, binding *TaskTraceTeamBinding, notice *TaskTraceTeamNotification) {
	if notice.NodeID == "" {
		return
	}
	notice.TaskID = binding.NodeTasks[notice.NodeID]
	notice.CommentID = 0
	if notice.TaskID == 0 || s == nil {
		return
	}
	references, loaded := index[notice.TaskID]
	// A locally removed view keeps its node mapping for undo and pending
	// edits. Cache an unavailable target as nil only for this request.
	if !loaded {
		task, err := GetTaskByIDSimple(s, notice.TaskID)
		if err != nil || task.TaskTraceHiddenBy != 0 {
			index[notice.TaskID] = nil
			loaded = true
		}
	}
	if loaded && references == nil {
		notice.TaskID = 0
		return
	}
	if notice.SharedCommentID == "" {
		return
	}
	if !loaded {
		var comments []*TaskComment
		if err := s.Cols("id", "comment").Where("task_id = ?", notice.TaskID).Find(&comments); err != nil {
			return
		}
		references = make(map[string]taskTraceTeamNoticeComment, len(comments))
		for _, comment := range comments {
			if marker, ok := taskTraceTeamReadMarker(comment.Comment); ok {
				references[marker.ID] = taskTraceTeamNoticeComment{
					id:   comment.ID,
					item: taskTraceActivityItem(comment.Comment),
				}
			}
		}
		index[notice.TaskID] = references
	}
	found := references[notice.SharedCommentID]
	notice.CommentID = found.id
	if notice.OutstandingID == "" {
		notice.OutstandingID = found.item
	}
}

func taskTraceTeamNotifications(s *xorm.Session, binding *TaskTraceTeamBinding, username string) []TaskTraceTeamNotification {
	return taskTraceTeamScanNotices(s, binding, username, nil, nil)
}

type taskTraceTeamNoticeVisitor func(notice TaskTraceTeamNotification, path string, visible bool)

func taskTraceTeamScanNotices(s *xorm.Session, binding *TaskTraceTeamBinding, username string, manifest *TaskTraceTeamManifest, visit taskTraceTeamNoticeVisitor) []TaskTraceTeamNotification {
	return taskTraceTeamScanInbox(s, binding, username, manifest, visit, nil)
}

func taskTraceTeamScanInbox(s *xorm.Session, binding *TaskTraceTeamBinding, username string, manifest *TaskTraceTeamManifest, visit taskTraceTeamNoticeVisitor, route *taskTraceNoticeRoute) []TaskTraceTeamNotification {
	inbox := binding
	if route != nil {
		inbox = &TaskTraceTeamBinding{Repository: binding.Repository, ShareID: route.source.ShareID}
	}
	dir := filepath.Join(taskTraceTeamShareDir(inbox.Repository, inbox.ShareID), "notifications", strings.ToLower(username))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	read, _ := taskTraceTeamLoadNotificationReads(inbox, username)
	history, _ := taskTraceNotificationHistoryLoad(username)
	result := []TaskTraceTeamNotification{}
	targets := taskTraceTeamNoticeIndex{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
			continue
		}
		// The source file of a linked event stays in its original inbox.
		// Skip already cleared events before opening files on a network share.
		if route != nil && !route.pending(entry.Name(), history.Dismissed) {
			continue
		}
		var notice TaskTraceTeamNotification
		path := filepath.Join(dir, entry.Name())
		if taskTraceTeamReadJSON(path, &notice) == nil {
			if history.Dismissed[taskTraceTeamNotificationHistoryKey(binding.ShareID, notice.ID)] {
				continue
			}
			if route != nil {
				if !route.retarget(&notice, manifest, entry.Name()) {
					continue
				}
				path = "" // The local event receipt suffices. Never delete from an unimported inbox.
			}
			notice.ShareID = binding.ShareID
			notice.Read = read[notice.ID] || history.ReadEvents[notice.ID]
			notice.Avatar = taskTraceTeamSafeAvatar(notice.Avatar)
			targets.resolve(s, binding, &notice)
			visible := taskTraceTeamNoticeVisible(binding, &notice) && (manifest == nil || taskTraceTeamCanReadNotice(manifest, username, &notice))
			if route != nil && (!visible || !route.permits(notice.origin, &notice, username)) {
				continue
			}
			if visit != nil {
				visit(notice, path, visible)
			}
			if visible {
				result = append(result, notice)
			}
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Created.After(result[j].Created) })
	return result
}

func taskTraceTeamProfiles(binding *TaskTraceTeamBinding) []TaskTraceTeamMemberProfile {
	profiles := map[string]TaskTraceTeamMemberProfile{}
	for _, member := range binding.Members {
		profiles[taskTraceTeamProfileKey(member)] = TaskTraceTeamMemberProfile{Username: member}
	}
	snapshots, err := taskTraceTeamReadSnapshots(binding)
	if err == nil {
		for _, snapshot := range taskTraceTeamLatestActorSnapshots(snapshots) {
			key := taskTraceTeamProfileKey(snapshot.Actor)
			profile := profiles[key]
			profile.Username = snapshot.Actor
			if safe := taskTraceTeamSafeAvatar(snapshot.Avatar); safe != "" {
				profile.Avatar = safe
			}
			profiles[key] = profile
		}
	}
	result := make([]TaskTraceTeamMemberProfile, 0, len(profiles))
	for _, profile := range profiles {
		result = append(result, profile)
	}
	sort.Slice(result, func(i, j int) bool { return strings.ToLower(result[i].Username) < strings.ToLower(result[j].Username) })
	return result
}

func taskTraceTeamProfileKey(username string) string {
	return strings.ToLower(taskTraceTeamMembershipName(username))
}

func taskTraceTeamStoredProfiles(s *xorm.Session) ([]TaskTraceTeamMemberProfile, error) {
	accounts := []*user.User{}
	if err := s.Where("issuer = ?", taskTraceWindowsTeamIssuer).Find(&accounts); err != nil {
		return nil, err
	}
	profiles := make([]TaskTraceTeamMemberProfile, 0, len(accounts))
	for _, account := range accounts {
		email := strings.TrimSpace(account.Email)
		if strings.HasSuffix(strings.ToLower(email), "@tasktrace.invalid") {
			email = ""
		}
		profiles = append(profiles, TaskTraceTeamMemberProfile{
			Username: account.Username, AccountName: account.Subject,
			DisplayName: account.Name, Email: email,
		})
	}
	return profiles, nil
}

func taskTraceTeamMergeProfile(current, incoming TaskTraceTeamMemberProfile) TaskTraceTeamMemberProfile {
	if incoming.Username != "" {
		current.Username = incoming.Username
	}
	if incoming.AccountName != "" {
		current.AccountName = incoming.AccountName
	}
	if incoming.DisplayName != "" {
		current.DisplayName = incoming.DisplayName
	}
	if incoming.Email != "" {
		current.Email = incoming.Email
	}
	if incoming.Avatar != "" {
		current.Avatar = incoming.Avatar
	}
	return current
}

func taskTraceTeamStatusLocked(s *xorm.Session, a web.Auth, state taskTraceTeamState) (TaskTraceTeamStatus, error) {
	return taskTraceTeamStatusLockedWithAccessScan(s, a, state, true, nil)
}

func taskTraceTeamStatusLockedFast(s *xorm.Session, a web.Auth, state taskTraceTeamState) (TaskTraceTeamStatus, error) {
	return taskTraceTeamStatusLockedWithAccessScan(s, a, state, false, nil)
}

// Current and archived notices must use the same live rights. When the
// share is offline, keep the last applied membership and restrictions.
func taskTraceTeamStatusManifest(binding *TaskTraceTeamBinding, username string) (TaskTraceTeamManifest, error) {
	manifest := TaskTraceTeamManifest{Owner: binding.Owner, Members: binding.Members}
	manifestErr := taskTraceTeamReadManifest(filepath.Join(taskTraceTeamShareDir(binding.Repository, binding.ShareID), "manifest.json"), &manifest)
	if manifestErr != nil {
		manifest = TaskTraceTeamManifest{Owner: binding.Owner, Members: binding.Members}
	}
	if manifestErr == nil && !taskTraceTeamContainsMember(manifest.Members, username) && !taskTraceTeamMembersEqual(binding.Owner, username) {
		return TaskTraceTeamManifest{}, errTaskTraceMembershipRemoved
	}
	if len(binding.DeniedRead) > 0 {
		if manifest.Permissions == nil {
			manifest.Permissions = map[string][]TaskTraceTeamMemberPermission{}
		}
		// Status remains at most as permissive as the last applied view,
		// including when a network error prevents reading the manifest.
		for key := range binding.DeniedRead {
			if manifestErr != nil || !strings.Contains(key, taskTraceTeamOutstandingPermissionSeparator) {
				manifest.Permissions[key] = []TaskTraceTeamMemberPermission{{Username: username}}
			}
		}
	}
	manifest.Members = taskTraceTeamNormalizeMembers(manifest.Members, manifest.Owner)
	return manifest, manifestErr
}

func taskTraceTeamCanReadNotice(manifest *TaskTraceTeamManifest, username string, notice *TaskTraceTeamNotification) bool {
	return notice.NodeID == "" || (taskTraceTeamCan(manifest, notice.NodeID, "", username, false) &&
		taskTraceTeamCan(manifest, notice.NodeID, notice.OutstandingID, username, false))
}

func taskTraceTeamStatusLockedWithAccessScan(s *xorm.Session, a web.Auth, state taskTraceTeamState, scanAccess bool, visit taskTraceTeamNoticeVisitor) (TaskTraceTeamStatus, error) {
	u, err := user.GetFromAuth(a)
	if err != nil {
		return TaskTraceTeamStatus{}, err
	}
	root := taskTraceTeamRoot()
	repository := taskTraceTeamRepositoryInfoCached(root)
	if scanAccess {
		repository = taskTraceTeamRepositoryInfo(root)
	}
	status := TaskTraceTeamStatus{Enabled: taskTraceTeamEnabled(), Username: u.Username, Repository: repository, UnassignedMembers: []string{}, Bindings: []TaskTraceTeamBindingStatus{}, Conflicts: []TaskTraceTeamConflict{}, Notifications: []TaskTraceTeamNotification{}, Profiles: []TaskTraceTeamMemberProfile{}}
	status.UnassignedMembers = taskTraceTeamUnassignedMembers(state, status.Repository.Candidates, u.Username)
	requiredAccess := []TaskTraceTeamRepositoryMember{}
	profiles := map[string]TaskTraceTeamMemberProfile{
		taskTraceTeamProfileKey(u.Username): {Username: u.Username, DisplayName: u.Name, Email: u.Email, Avatar: taskTraceTeamAvatarDataURI(s, u.Username)},
	}
	for _, binding := range state.Bindings {
		manifest, manifestErr := taskTraceTeamStatusManifest(&binding, u.Username)
		if errors.Is(manifestErr, errTaskTraceMembershipRemoved) {
			continue
		}
		if manifestErr == nil {
			// Names remain visible while a share is offline, but an unreadable
			// manifest cannot authorize adding Windows access for those names.
			requiredAccess = append(requiredAccess, taskTraceTeamManifestRequiredAccess(&manifest, u.Username)...)
		}
		ids := make([]int64, 0, len(binding.NodeTasks))
		for node, id := range binding.NodeTasks {
			if taskTraceTeamCan(&manifest, node, "", u.Username, false) {
				ids = append(ids, id)
			}
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		rootTitle := ""
		if task, taskErr := GetTaskByIDSimple(s, binding.RootTaskID); taskErr == nil {
			if task.TaskTraceHiddenBy == taskTraceAccessHidden || (task.TaskTraceHiddenBy != 0 && len(binding.Conflicts) == 0 && binding.LastError == "") {
				continue
			}
			rootTitle = task.Title
		}
		permissionTargets := taskTraceTeamPermissionTargets(s, &binding, &manifest, u.Username)
		canManagePermissions := strings.EqualFold(binding.Owner, u.Username)
		if !canManagePermissions {
			for _, target := range permissionTargets {
				if target.CanManage {
					canManagePermissions = true
					break
				}
			}
		}
		binding.Conflicts = slices.DeleteFunc(slices.Clone(binding.Conflicts), func(c TaskTraceTeamConflict) bool {
			id, item := strings.CutPrefix(c.Field, "outstanding:")
			return !taskTraceTeamCan(&manifest, c.NodeID, "", u.Username, false) || (item && !taskTraceTeamCan(&manifest, c.NodeID, id, u.Username, false))
		})
		conflicts := taskTraceTeamConflictPreviews(&binding)
		link, noticeLinks := taskTraceTeamBindingAddress(&binding)
		row := TaskTraceTeamBindingStatus{
			Repository: binding.Repository,
			ShareID:    binding.ShareID, Owner: binding.Owner, Members: manifest.Members, RootTaskID: binding.RootTaskID, RootTaskTitle: rootTitle,
			TaskIDs: ids, Link: link, MemberLink: taskTraceTeamEncodeMembersLink(manifest.Members),
			Notify: binding.Notify, CanManagePermissions: canManagePermissions,
			PermissionTargets: permissionTargets,
			LastSync:          binding.LastSync, LastError: binding.LastError, Conflicts: conflicts,
		}
		status.Bindings = append(status.Bindings, row)
		status.Conflicts = append(status.Conflicts, conflicts...)
		notices := taskTraceTeamScanNotices(s, &binding, u.Username, &manifest, visit)
		status.Notifications = append(status.Notifications, notices...)
		if manifestErr == nil && len(noticeLinks) > 0 {
			extra := noticeLinks.inbox(s, &state, &binding, &manifest, u.Username, visit)
			status.Notifications = append(status.Notifications, extra...)
		}
		for _, profile := range taskTraceTeamProfiles(&binding) {
			key := taskTraceTeamProfileKey(profile.Username)
			profiles[key] = taskTraceTeamMergeProfile(profiles[key], profile)
		}
	}
	status.Repository.PendingMembers = taskTraceTeamMissingRepositoryAccess(status.Repository.Members, requiredAccess)
	storedProfiles, err := taskTraceTeamStoredProfiles(s)
	if err != nil {
		return TaskTraceTeamStatus{}, err
	}
	for _, profile := range storedProfiles {
		key := taskTraceTeamProfileKey(profile.Username)
		profiles[key] = taskTraceTeamMergeProfile(profiles[key], profile)
	}
	for _, profile := range profiles {
		status.Profiles = append(status.Profiles, profile)
	}
	sort.Slice(status.Profiles, func(i, j int) bool {
		return strings.ToLower(status.Profiles[i].Username) < strings.ToLower(status.Profiles[j].Username)
	})
	avatarByActor := map[string]string{}
	for _, profile := range status.Profiles {
		avatarByActor[strings.ToLower(profile.Username)] = profile.Avatar
	}
	status.Notifications = taskTraceTeamDistinctNotices(status.Notifications)
	for i := range status.Notifications {
		if status.Notifications[i].Avatar == "" {
			status.Notifications[i].Avatar = avatarByActor[strings.ToLower(status.Notifications[i].Actor)]
		}
	}
	sort.Slice(status.Notifications, func(i, j int) bool { return status.Notifications[i].Created.After(status.Notifications[j].Created) })
	return status, nil
}

func TaskTraceTeamReadStatus(s *xorm.Session, a web.Auth, freshAccess ...bool) (TaskTraceTeamStatus, error) {
	if !taskTraceTeamEnabled() {
		return TaskTraceTeamStatus{Enabled: false}, nil
	}
	if len(freshAccess) > 0 && freshAccess[0] {
		// Opening member management explicitly rechecks ACL edits made in Explorer.
		// Routine status polling still shares the short-lived Windows scan cache.
		taskTraceWindowsAccessCache.invalidate(taskTraceTeamRoot())
	}
	// State and shared manifests are replaced atomically. Reading a snapshot does
	// not need the mutation lock, and must remain available while a slow network
	// share or Windows administrator prompt is delaying a write operation.
	state, err := taskTraceTeamLoadState()
	if err != nil {
		return TaskTraceTeamStatus{}, err
	}
	return taskTraceTeamStatusLocked(s, a, state)
}

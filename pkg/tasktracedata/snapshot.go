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

package tasktracedata

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var errSnapshotChanged = errors.New("source data changed during the copy; retry the backup or import")

// Work only in directories created by this attempt. A retry must not include
// files left over from the failed copy or another installation's staging area.
func stageBackup(root string, capture func(string, string) error) (string, error) {
	for attempt := 0; ; attempt++ {
		staging, err := os.MkdirTemp(root, ".tasktrace-staging-")
		if err != nil {
			return "", err
		}
		err = capture(staging, root)
		if err == nil {
			return staging, nil
		}
		if cleanupErr := os.RemoveAll(staging); cleanupErr != nil {
			return "", errors.Join(err, cleanupErr)
		}
		if attempt >= 2 || !errors.Is(err, errSnapshotChanged) {
			return "", err
		}
	}
}

func snapshotBackup(staging, root string) error {
	data, team := filepath.Join(staging, "data"), filepath.Join(staging, "teamData")
	err := withStableDatabase(filepath.Join(dataRoot(), "tasktrace.db"), func() error {
		if err := snapshotData(data); err != nil {
			return err
		}
		if err := copyTeamData(teamDataRoot(), team, false); err != nil {
			return fmt.Errorf("copy team data: %w", err)
		}
		if err := backupBoundLocalTeamShares(data, team, root); err != nil {
			return fmt.Errorf("copy active collaboration data: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return validateDataset(data, team)
}

// Compare data_version on the same connection. A writer committing while
// attachments or team-sync.json are copied can otherwise leave metadata from
// a different generation than the database. No long-lived read lock is needed.
func withStableDatabase(path string, copyData func() error) error {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", sqliteFileURI(path)+"?mode=ro&_busy_timeout=2000")
	if err != nil {
		return err
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var before, after int64
	if err := conn.QueryRowContext(ctx, "PRAGMA data_version").Scan(&before); err != nil {
		return err
	}
	if err := copyData(); err != nil {
		return err
	}
	if err := conn.QueryRowContext(ctx, "PRAGMA data_version").Scan(&after); err != nil {
		return err
	}
	if before != after {
		return errSnapshotChanged
	}
	return nil
}

func sameSnapshotFile(a, b fs.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// Resolve through the closest existing ancestor, including a directory
// junction, before creating staging folders that a recursive copy could enter.
func checkCopyDestination(source, destination string) error {
	from, err := filepath.EvalSymlinks(source)
	if err != nil {
		return err
	}
	for parent := destination; ; parent = filepath.Dir(parent) {
		resolved, resolveErr := filepath.EvalSymlinks(parent)
		if resolveErr == nil {
			suffix, err := filepath.Rel(parent, destination)
			if err != nil {
				return err
			}
			if pathContains(from, filepath.Join(resolved, suffix)) {
				return fmt.Errorf("copy destination cannot be inside %s", from)
			}
			return nil
		}
		if !errors.Is(resolveErr, os.ErrNotExist) || filepath.Dir(parent) == parent {
			return resolveErr
		}
	}
}

var (
	syncJSONTemp = regexp.MustCompile(`(?i)\.json\.tmp-[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$`)
	shareTemp    = regexp.MustCompile(`(?i)^attachments/[0-9a-f]{64}\.tmp-[0-9]+$`)
)

func syncStateArtifact(name string) bool {
	return (strings.HasPrefix(name, "team-sync.json.") || strings.HasPrefix(name, "team-sync-recovery/")) && syncJSONTemp.MatchString(name)
}

func shareArtifact(relative string) bool {
	return relative == ".tasktrace-write.lock" || shareTemp.MatchString(relative) ||
		(!strings.HasPrefix(relative, "attachments/") && syncJSONTemp.MatchString(relative))
}

func copyTeamData(source, destination string, exact bool) error {
	if exact {
		return copyDirectoryFiltered(source, destination, nil)
	}
	return copyLiveTeamData(source, destination, func(relative string, entry fs.DirEntry) bool {
		if entry.IsDir() {
			return true
		}
		parts := strings.SplitN(filepath.ToSlash(relative), "/", 3)
		return len(parts) != 3 || parts[0] != "tasks" || !shareArtifact(parts[2])
	})
}

func copyTeamShare(source, destination string) error {
	return copyLiveTeamData(source, destination, func(relative string, entry fs.DirEntry) bool {
		return entry.IsDir() || !shareArtifact(filepath.ToSlash(relative))
	})
}

// A collaborator can replace an actor snapshot or manifest after the
// individual file has already been copied. Recheck the committed JSON set,
// including additions and removals, without re-reading every attachment.
func copyLiveTeamData(source, destination string, include func(string, fs.DirEntry) bool) error {
	if err := copyDirectoryFiltered(source, destination, include); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: %w", errSnapshotChanged, err)
		}
		return err
	}
	committed := func(path string) bool { return strings.EqualFold(filepath.Ext(path), ".json") }
	copied, err := digestFiles(destination, committed)
	if err != nil {
		return err
	}
	current, err := digestFiles(source, committed)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && current != copied) {
		return errSnapshotChanged
	}
	return err
}

// Pre-existing backups may contain process-local locks. Only drop those
// after verifying the original payload, and only in the private staging tree.
func dropStagedLocks(team string) error {
	tasks := filepath.Join(team, "tasks")
	entries, err := os.ReadDir(tasks)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		lock := filepath.Join(tasks, entry.Name(), ".tasktrace-write.lock")
		if info, err := os.Lstat(lock); err == nil && info.Mode().IsRegular() {
			if err := os.Remove(lock); err != nil {
				return err
			}
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

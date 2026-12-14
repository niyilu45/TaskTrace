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
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// A manifest describes a particular payload. Notes are user annotations and
// are deliberately not included in its version 1 digest.
func verifyBackupPayload(root string, manifest backupManifest) error {
	if manifest.Version != 1 || manifest.CreatedAt.IsZero() || manifest.Digest == "" {
		return errors.New("backup integrity check failed: invalid or unsupported manifest")
	}
	digest, err := directoryDigest(root)
	if err != nil {
		return fmt.Errorf("backup integrity check failed: %w", err)
	}
	if digest != manifest.Digest {
		return errors.New("backup integrity check failed: data or teamData is missing or changed")
	}
	return nil
}

func validBackupCopy(root string, entry backupEntry) bool {
	return validateManagedBackup(root, entry.path) == nil && verifyBackupPayload(entry.path, entry.manifest) == nil
}

func validateDataset(data, team string) error {
	if _, err := inspectCandidate(data); err != nil {
		return fmt.Errorf("verify database: %w", err)
	}
	if _, err := countTeamShares(team); err != nil {
		return fmt.Errorf("verify collaboration data: %w", err)
	}
	return nil
}

func safeForRetention(root string, entry backupEntry) bool {
	return validBackupCopy(root, entry) && protectBoundRepositories(entry.path) == nil &&
		validateDataset(filepath.Join(entry.path, "data"), filepath.Join(entry.path, "teamData")) == nil
}

// Legacy data copied directly from another installation has no manifest.
// When one exists, verify the exact files to be activated before rebasing.
func sourceBackupManifest(data string) (*backupManifest, error) {
	if !strings.EqualFold(filepath.Base(data), "data") {
		return nil, nil
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(data), "backup-manifest.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var manifest backupManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, fmt.Errorf("backup integrity check failed: %w", err)
	}
	return &manifest, nil
}

// After recovery the local collaboration endpoint may still be outside
// TASKTRACE_TEAM_ROOT. In particular, never prune a copy in active use.
// Offline UNC endpoints must not be contacted by local backup management.
func protectBoundRepositories(path string) error {
	state, err := readRecoveryJSON(filepath.Join(dataRoot(), "team-sync.json"))
	if err != nil || state == nil || len(state["bindings"]) == 0 {
		return err
	}
	var bindings []struct {
		Repository string `json:"repository"`
	}
	if err := json.Unmarshal(state["bindings"], &bindings); err != nil {
		return err
	}
	for _, binding := range bindings {
		repository := strings.TrimSpace(binding.Repository)
		if repository != "" && (pathContains(path, repository) || pathContains(repository, path)) {
			return errors.New("backup overlaps an active collaboration repository")
		}
		if repository == "" || strings.HasPrefix(repository, `\\`) || strings.HasPrefix(repository, "//") {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(repository); err == nil {
			repository = resolved
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if pathContains(path, repository) || pathContains(repository, path) {
			return errors.New("backup overlaps an active collaboration repository")
		}
	}
	return nil
}

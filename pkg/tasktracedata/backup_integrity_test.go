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
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"xorm.io/xorm"
)

func TestBackupRepairsCorruptSnapshotWithoutActivatingIt(t *testing.T) {
	root := recoveryEnvironment(t)
	createRecoveryTeam(t, dataRoot(), teamDataRoot())
	settings := filepath.Join(root, "tasktrace-settings.json")
	require.NoError(t, os.WriteFile(settings, []byte("{}"), 0o600))
	created, err := runBackup(time.Now().Add(-time.Minute))
	require.NoError(t, err)
	attachment := filepath.Join(created.Directory, "teamData/tasks/shared-task/attachments/image")
	require.NoError(t, os.WriteFile(attachment, []byte("wrong-bytes"), 0o600))
	_, err = Import(TaskTraceDataImportRequest{DataDirectory: filepath.Join(created.Directory, "data")})
	require.ErrorContains(t, err, "integrity")
	require.Equal(t, "{}", string(requireFile(t, settings)))
	require.NoDirExists(t, filepath.Join(root, "data/imports"))
	_, err = Detect(created.Directory)
	require.ErrorContains(t, err, "integrity")
	repaired, err := RunBackup()
	require.NoError(t, err)
	require.True(t, repaired.Created)
	require.Equal(t, created.Digest, repaired.Digest)
	require.Equal(t, "wrong-bytes", string(requireFile(t, attachment)), "keep damaged copies for manual recovery")
	listed, err := ListRecoverableBackups()
	require.NoError(t, err)
	require.Len(t, listed.Backups, 1)
	require.Equal(t, filepath.Join(repaired.Directory, "data"), listed.Backups[0].Candidate.DataDirectory)
	_, err = Import(TaskTraceDataImportRequest{DataDirectory: listed.Backups[0].Candidate.DataDirectory})
	require.NoError(t, err)
}

func TestBackupPruningProtectsLiveAndIntactCopies(t *testing.T) {
	for _, scenario := range []string{"active data", "broken newer backup", "active collaboration endpoint"} {
		t.Run(scenario, func(t *testing.T) {
			root := recoveryEnvironment(t)
			createRecoveryTeam(t, dataRoot(), teamDataRoot())
			now := time.Now()
			older, err := runBackup(now.Add(-7 * 24 * time.Hour))
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(teamDataRoot(), "extra"), []byte("more"), 0o600))
			newer, err := runBackup(now)
			require.NoError(t, err)
			switch scenario {
			case "active data":
				t.Setenv("TASKTRACE_DATA_ROOT", filepath.Join(older.Directory, "data"))
			case "broken newer backup":
				require.NoError(t, os.Remove(filepath.Join(newer.Directory, "teamData/extra")))
			case "active collaboration endpoint":
				state, err := readRecoveryJSON(filepath.Join(dataRoot(), "team-sync.json"))
				require.NoError(t, err)
				var bindings []map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(state["bindings"], &bindings))
				bindings[0]["repository"], err = json.Marshal(filepath.Join(older.Directory, "teamData"))
				require.NoError(t, err)
				state["bindings"], err = json.Marshal(bindings)
				require.NoError(t, err)
				raw, err := json.Marshal(state)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(dataRoot(), "team-sync.json"), raw, 0o600))
			}
			settings := DefaultBackupSettings()
			settings.RetentionDays = 1
			settings.MinimumBackups = 1
			removed, err := pruneBackups(filepath.Join(root, settings.Directory), settings, now)
			require.NoError(t, err)
			require.Zero(t, removed)
			require.FileExists(t, filepath.Join(older.Directory, "data/tasktrace.db"))
			require.FileExists(t, filepath.Join(older.Directory, "teamData/tasks/shared-task/attachments/image"))
		})
	}
}

func TestBackupSkipsTransientTeamWrites(t *testing.T) {
	recoveryEnvironment(t)
	createRecoveryTeam(t, dataRoot(), teamDataRoot())
	tmp := ".tmp-fffc7c9b-d40e-4bbb-bd9b-315d46c5660b"
	paths := []string{
		"data/team-sync.json" + tmp,
		"data/team-sync-recovery/checkpoint.json" + tmp,
		"teamData/tasks/shared-task/.tasktrace-write.lock",
		"teamData/tasks/shared-task/manifest.json" + tmp,
		"teamData/tasks/shared-task/actors/colleague/device.json" + tmp,
		"teamData/tasks/shared-task/attachments/" + strings.Repeat("a", 64) + ".tmp-129032",
	}
	attachment := filepath.Join(teamDataRoot(), "tasks/shared-task/attachments/.tasktrace-write.lock")
	require.NoError(t, os.WriteFile(attachment, []byte("attachment"), 0o600))
	first, err := runBackup(time.Now().Add(-time.Minute))
	require.NoError(t, err)
	for _, name := range paths {
		container, relative, _ := strings.Cut(name, "/")
		root := map[string]string{"data": dataRoot(), "teamData": teamDataRoot()}[container]
		path := filepath.Join(root, relative)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte("pending"), 0o600))
	}
	next, err := RunBackup()
	require.NoError(t, err)
	require.True(t, next.Skipped)
	require.FileExists(t, filepath.Join(first.Directory, "teamData/tasks/shared-task/attachments/.tasktrace-write.lock"))
}

func TestBackupMalformedBindingsNeverPublishPartialCopy(t *testing.T) {
	root := recoveryEnvironment(t)
	first, err := RunBackup()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dataRoot(), "team-sync.json"), []byte("{"), 0o600))
	_, err = RunBackup()
	require.Error(t, err)
	require.FileExists(t, filepath.Join(first.Directory, "data/tasktrace.db"))
	listed, err := ListRecoverableBackups()
	require.NoError(t, err)
	require.Len(t, listed.Backups, 1, "a damaged live collaboration file must not prevent access to healthy backups")
	require.Error(t, DeleteBackup(listed.Backups[0].ID))
	entries, err := os.ReadDir(filepath.Join(root, "backups"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestDataRecoveryOnlineWALUsesCommittedSnapshot(t *testing.T) {
	recoveryEnvironment(t)
	data := t.TempDir()
	createRecoveryDatabase(t, data, 2)
	engine, err := xorm.NewEngine("sqlite3", filepath.Join(data, "tasktrace.db")+"?_journal_mode=WAL")
	require.NoError(t, err)
	defer engine.Close()
	_, err = engine.Insert(&recoveryTask{})
	require.NoError(t, err)
	editor := engine.NewSession()
	defer editor.Close()
	require.NoError(t, editor.Begin())
	_, err = editor.Insert(&recoveryTask{})
	require.NoError(t, err)
	result, err := Import(TaskTraceDataImportRequest{DataDirectory: data})
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join(result.DataDirectory, "tasktrace.db-shm"))
	require.NoFileExists(t, filepath.Join(result.DataDirectory, "tasktrace.db-wal"))
	candidate, err := inspectCandidate(result.DataDirectory)
	require.NoError(t, err)
	require.Equal(t, int64(3), candidate.Tasks)
}

func TestBackupRetriesConcurrentChangesWithoutPublishingStaleFiles(t *testing.T) {
	recoveryEnvironment(t)
	root := t.TempDir()
	database := filepath.Join(dataRoot(), "tasktrace.db")
	engine, err := xorm.NewEngine("sqlite3", database+"?_journal_mode=WAL")
	require.NoError(t, err)
	defer engine.Close()
	_, err = engine.Exec("CREATE TABLE progress (body TEXT)")
	require.NoError(t, err)
	_, err = engine.Exec("INSERT INTO progress VALUES ('original')")
	require.NoError(t, err)
	attempts := 0
	staging, err := stageBackup(root, func(staging, _ string) error {
		attempts++
		return withStableDatabase(database, func() error {
			require.NoError(t, snapshotSQLite(database, filepath.Join(staging, "saved.db")))
			if attempts == 1 {
				require.NoError(t, os.WriteFile(filepath.Join(staging, "obsolete"), []byte("partial"), 0o600))
				_, err := engine.Exec("UPDATE progress SET body='new text'")
				require.NoError(t, err)
			}
			return nil
		})
	})
	require.NoError(t, err)
	require.Equal(t, 2, attempts)
	require.NoFileExists(t, filepath.Join(staging, "obsolete"))
	copied, err := xorm.NewEngine("sqlite3", filepath.Join(staging, "saved.db"))
	require.NoError(t, err)
	defer copied.Close()
	rows, err := copied.QueryString("SELECT body FROM progress")
	require.NoError(t, err)
	require.Equal(t, "new text", rows[0]["body"])
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestDataRecoveryFailedSettingsWriteRollsBackBothDirectories(t *testing.T) {
	root := recoveryEnvironment(t)
	existing := requireFile(t, filepath.Join(dataRoot(), "tasktrace.db"))
	settingsPath := filepath.Join(root, "tasktrace-settings.json")
	require.NoError(t, os.WriteFile(settingsPath, []byte("null"), 0o600))
	_, err := WriteBackupSettings(DefaultBackupSettings())
	require.Error(t, err)
	data := t.TempDir()
	createRecoveryDatabase(t, data, 3)
	_, err = Import(TaskTraceDataImportRequest{DataDirectory: data})
	require.ErrorContains(t, err, "invalid TaskTrace settings")
	require.Equal(t, "null", string(requireFile(t, settingsPath)))
	require.Equal(t, existing, requireFile(t, filepath.Join(dataRoot(), "tasktrace.db")))
	for _, relative := range []string{"data/imports", "teamData/imports", ".cache/data-import-staging"} {
		entries, err := os.ReadDir(filepath.Join(root, relative))
		require.NoError(t, err)
		require.Empty(t, entries)
	}
}

func TestDataRecoveryRefusesAncestorOfImportCache(t *testing.T) {
	root := recoveryEnvironment(t)
	data := t.TempDir()
	createRecoveryDatabase(t, data, 2)
	_, err := Import(TaskTraceDataImportRequest{DataDirectory: data, TeamDataDirectory: filepath.Dir(root)})
	require.ErrorContains(t, err, "cannot be inside")
	require.NoFileExists(t, filepath.Join(root, "tasktrace-settings.json"))
}

func TestBackupTeamMutationAfterFileCopyIsRejected(t *testing.T) {
	source, target := t.TempDir(), t.TempDir()
	actor := filepath.Join(source, "actor.json")
	require.NoError(t, os.WriteFile(actor, []byte("first"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(source, "manifest.json"), []byte("{}"), 0o600))
	err := copyLiveTeamData(source, target, func(name string, _ fs.DirEntry) bool {
		if name == "manifest.json" {
			// Simulate a second computer committing after actor.json was copied.
			require.NoError(t, writeFileAtomic(actor, []byte("later"), 0o600))
		}
		return true
	})
	require.ErrorIs(t, err, errSnapshotChanged)
	require.Equal(t, "first", string(requireFile(t, filepath.Join(target, "actor.json"))))
	require.Equal(t, "later", string(requireFile(t, actor)))
}

func TestBackupPersistentChangesStopAfterThreeAttempts(t *testing.T) {
	root := t.TempDir()
	calls := 0
	_, err := stageBackup(root, func(staging, _ string) error {
		calls++
		require.NoError(t, os.WriteFile(filepath.Join(staging, "partial"), []byte("temporary"), 0o600))
		return errSnapshotChanged
	})
	require.ErrorIs(t, err, errSnapshotChanged)
	require.Equal(t, 3, calls)
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestBackupEmptyDatabaseCannotReplaceRecoverableCopy(t *testing.T) {
	root := recoveryEnvironment(t)
	settings := DefaultBackupSettings()
	settings.RetentionDays = 1
	settings.MinimumBackups = 1
	_, err := WriteBackupSettings(settings)
	require.NoError(t, err)
	older, err := runBackup(time.Now().Add(-7 * 24 * time.Hour))
	require.NoError(t, err)
	engine, err := xorm.NewEngine("sqlite3", filepath.Join(dataRoot(), "tasktrace.db"))
	require.NoError(t, err)
	defer engine.Close()
	for _, statement := range []string{"DELETE FROM tasks", "DELETE FROM projects", "DELETE FROM users"} {
		_, err := engine.Exec(statement)
		require.NoError(t, err)
	}
	_, err = RunBackup()
	require.ErrorContains(t, err, "does not contain TaskTrace data")
	require.FileExists(t, filepath.Join(older.Directory, "data/tasktrace.db"))
	entries, err := os.ReadDir(filepath.Join(root, "backups"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestDataRecoveryPairedImportsIgnoreUnmatchedSiblings(t *testing.T) {
	recoveryEnvironment(t)
	data, team := t.TempDir(), t.TempDir()
	createRecoveryDatabase(t, filepath.Join(data, "imports/a"), 1)
	pair := filepath.Join(data, "imports/b")
	createRecoveryDatabase(t, pair, 2)
	createRecoveryTeam(t, pair, filepath.Join(team, "imports/b"))
	result, err := Detect(data, team)
	require.NoError(t, err)
	require.Len(t, result.Candidates, 1)
	require.Equal(t, pair, result.Candidates[0].DataDirectory)
	require.Equal(t, 1, result.Candidates[0].TeamShares)
}

func TestBackupOlderSnapshotRestoresWithoutStaleLock(t *testing.T) {
	recoveryEnvironment(t)
	createRecoveryTeam(t, dataRoot(), teamDataRoot())
	backup, err := RunBackup()
	require.NoError(t, err)
	lock := "tasks/shared-task/.tasktrace-write.lock"
	lockPath := filepath.Join(backup.Directory, "teamData", lock)
	require.NoError(t, os.WriteFile(lockPath, []byte("old process"), 0o600))
	manifest, err := sourceBackupManifest(filepath.Join(backup.Directory, "data"))
	require.NoError(t, err)
	require.NotNil(t, manifest)
	manifest.Digest, err = directoryDigest(backup.Directory)
	require.NoError(t, err)
	content, err := json.Marshal(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(backup.Directory, "backup-manifest.json"), content, 0o600))
	result, err := Import(TaskTraceDataImportRequest{DataDirectory: backup.Directory})
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join(result.TeamDataDirectory, lock))
	require.FileExists(t, lockPath)
}

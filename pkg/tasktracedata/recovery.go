// SPDX-License-Identifier: AGPL-3.0-or-later
package tasktracedata

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"xorm.io/xorm"
)

type TaskTraceDataCandidate struct {
	DataDirectory     string    `json:"data_directory" readOnly:"true" doc:"Absolute directory containing the detected TaskTrace database and local files."`
	TeamDataDirectory string    `json:"team_data_directory,omitempty" readOnly:"true" doc:"Detected teamData directory next to the old program, when present."`
	TeamShares        int       `json:"team_shares" readOnly:"true" doc:"Number of shared task groups in the selected team data repository."`
	DatabaseSize      int64     `json:"database_size" readOnly:"true" doc:"Size of tasktrace.db in bytes."`
	ModifiedAt        time.Time `json:"modified_at" readOnly:"true" doc:"Last modification time of tasktrace.db."`
	Tasks             int64     `json:"tasks" readOnly:"true" doc:"Number of task rows found in the candidate database."`
	Projects          int64     `json:"projects" readOnly:"true" doc:"Number of project rows found in the candidate database."`
	Users             int64     `json:"users" readOnly:"true" doc:"Number of user rows found in the candidate database."`
}

type TaskTraceDataDetection struct {
	CurrentDataDirectory     string                   `json:"current_data_directory" readOnly:"true" doc:"Data directory used by the running TaskTrace process."`
	CurrentTeamDataDirectory string                   `json:"current_team_data_directory" readOnly:"true" doc:"teamData directory used by the running TaskTrace process."`
	Candidates               []TaskTraceDataCandidate `json:"candidates" readOnly:"true" doc:"Valid old TaskTrace datasets found outside the current data directory."`
}

type TaskTraceDataImportRequest struct {
	DataDirectory     string `json:"data_directory" minLength:"1" doc:"Detected old TaskTrace data directory to copy into protected local storage."`
	TeamDataDirectory string `json:"team_data_directory,omitempty" doc:"Optional old teamData directory to copy together with the personal data."`
}

type TaskTraceDataImportResult struct {
	DataDirectory     string `json:"data_directory" readOnly:"true" doc:"New protected data directory prepared from the old dataset."`
	TeamDataDirectory string `json:"team_data_directory" readOnly:"true" doc:"New protected teamData directory prepared from the old dataset."`
	BackupSettings    string `json:"backup_settings,omitempty" readOnly:"true" doc:"Backup of the previous tasktrace-settings.json, when one existed."`
	RestartRequired   bool   `json:"restart_required" readOnly:"true" doc:"Whether TaskTrace must be restarted before it uses the imported data."`
}

func Enabled() bool {
	return packageRoot() != "" && dataRoot() != "" && teamDataRoot() != ""
}

func Detect(extraPath string, selectedTeam ...string) (TaskTraceDataDetection, error) {
	if !Enabled() {
		return TaskTraceDataDetection{}, errors.New("TaskTrace local data recovery is unavailable")
	}

	currentData, err := canonicalDirectory(dataRoot())
	if err != nil {
		return TaskTraceDataDetection{}, fmt.Errorf("resolve current data directory: %w", err)
	}
	currentTeam, err := canonicalDirectory(teamDataRoot())
	if err != nil {
		return TaskTraceDataDetection{}, fmt.Errorf("resolve current team data directory: %w", err)
	}

	var paths []string
	if strings.TrimSpace(extraPath) != "" {
		manualPaths, manualErr := resolveCandidateDirectories(extraPath)
		if manualErr != nil {
			return TaskTraceDataDetection{}, manualErr
		}
		paths = manualPaths
	} else {
		for _, path := range knownCandidatePaths() {
			if discovered, scanErr := resolveCandidateDirectories(path); scanErr == nil {
				paths = append(paths, discovered...)
			}
		}
	}

	seen := map[string]bool{}
	candidates := make([]TaskTraceDataCandidate, 0, len(paths))
	var inspectionError error
	for _, path := range paths {
		candidatePath, candidateErr := canonicalDirectory(path)
		if candidateErr != nil || samePath(candidatePath, currentData) {
			continue
		}
		key := strings.ToLower(candidatePath)
		if seen[key] {
			continue
		}
		seen[key] = true
		candidate, inspectErr := inspectRecoveryPair(candidatePath, selectedTeam)
		if inspectErr == nil {
			candidates = append(candidates, candidate)
		} else if inspectionError == nil {
			// A missing or invalid sibling must not hide other valid pairs.
			inspectionError = inspectErr
		}
	}
	explicit := strings.TrimSpace(extraPath) != "" || (len(selectedTeam) > 0 && strings.TrimSpace(selectedTeam[0]) != "")
	if explicit && len(candidates) == 0 && inspectionError != nil {
		return TaskTraceDataDetection{}, inspectionError
	}

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].ModifiedAt.After(candidates[j].ModifiedAt)
	})

	return TaskTraceDataDetection{
		CurrentDataDirectory:     currentData,
		CurrentTeamDataDirectory: currentTeam,
		Candidates:               candidates,
	}, nil
}

func inspectRecoveryPair(path string, selectedTeam []string) (TaskTraceDataCandidate, error) {
	candidate, err := inspectRecoverySource(path)
	if err != nil {
		return TaskTraceDataCandidate{}, fmt.Errorf("找到数据库但无法读取，请确认已完整复制 data 文件夹：%w", err) //nolint:gosmopolitan // Actionable local recovery message for the Chinese desktop UI.
	}
	if len(selectedTeam) > 0 && strings.TrimSpace(selectedTeam[0]) != "" {
		candidate.TeamDataDirectory, err = resolveTeamDataDirectory(path, selectedTeam[0])
		if err != nil {
			return TaskTraceDataCandidate{}, fmt.Errorf("检测配套团队数据失败：%w", err) //nolint:gosmopolitan // Explain which of the two recovery paths failed.
		}
	}
	candidate.TeamShares, err = countTeamShares(candidate.TeamDataDirectory)
	if err != nil {
		return TaskTraceDataCandidate{}, fmt.Errorf("检测团队数据失败：%w", err) //nolint:gosmopolitan // Distinguish a team repository error from a personal database error.
	}
	return candidate, nil
}

func Import(request TaskTraceDataImportRequest) (TaskTraceDataImportResult, error) {
	backupRunMu.Lock()
	defer backupRunMu.Unlock()
	if !Enabled() {
		return TaskTraceDataImportResult{}, errors.New("TaskTrace local data recovery is unavailable")
	}

	sourceData, err := resolveCandidateDirectory(request.DataDirectory)
	if err != nil {
		return TaskTraceDataImportResult{}, err
	}
	currentData, err := canonicalDirectory(dataRoot())
	if err != nil {
		return TaskTraceDataImportResult{}, fmt.Errorf("resolve current data directory: %w", err)
	}
	if samePath(sourceData, currentData) {
		return TaskTraceDataImportResult{}, errors.New("the selected directory is already in use")
	}
	sourceCandidate, err := inspectCandidate(sourceData)
	if err != nil {
		return TaskTraceDataImportResult{}, err
	}

	stamp := time.Now().Format("20060102-150405.000000000")
	destinationData := filepath.Join(packageRoot(), "data", "imports", stamp)
	destinationTeam := filepath.Join(packageRoot(), "teamData", "imports", stamp)
	importCache := filepath.Join(packageRoot(), ".cache", "data-import-staging")
	if err = os.MkdirAll(importCache, 0o700); err != nil {
		return TaskTraceDataImportResult{}, err
	}
	stagingRoot, err := os.MkdirTemp(importCache, stamp+"-")
	if err != nil {
		return TaskTraceDataImportResult{}, err
	}
	defer os.RemoveAll(stagingRoot)
	stagedData := filepath.Join(stagingRoot, "data")
	stagedTeam := filepath.Join(stagingRoot, "teamData")
	if err := withStableDatabase(filepath.Join(sourceData, "tasktrace.db"), func() error {
		return stageImportedData(stagingRoot, sourceCandidate, request.TeamDataDirectory)
	}); err != nil {
		return TaskTraceDataImportResult{}, err
	}
	if err = rebaseImportedTeamBindings(stagedData, stagedTeam, destinationTeam); err != nil {
		return TaskTraceDataImportResult{}, fmt.Errorf("restore collaboration paths: %w", err)
	}
	if err = os.MkdirAll(filepath.Dir(destinationData), 0o700); err != nil {
		return TaskTraceDataImportResult{}, fmt.Errorf("prepare protected data directory: %w", err)
	}
	if err = os.MkdirAll(filepath.Dir(destinationTeam), 0o700); err != nil {
		return TaskTraceDataImportResult{}, fmt.Errorf("prepare protected team data directory: %w", err)
	}
	if err = renameDataFile(stagedData, destinationData); err != nil {
		return TaskTraceDataImportResult{}, fmt.Errorf("activate protected data directory: %w", err)
	}
	if err = renameDataFile(stagedTeam, destinationTeam); err != nil {
		_ = os.RemoveAll(destinationData)
		return TaskTraceDataImportResult{}, fmt.Errorf("activate protected team data directory: %w", err)
	}

	backupSettings, err := writeImportedSettings(destinationData, destinationTeam, stamp)
	if err != nil {
		_ = os.RemoveAll(destinationData)
		_ = os.RemoveAll(destinationTeam)
		return TaskTraceDataImportResult{}, err
	}

	return TaskTraceDataImportResult{
		DataDirectory:     destinationData,
		TeamDataDirectory: destinationTeam,
		BackupSettings:    backupSettings,
		RestartRequired:   true,
	}, nil
}

func stageImportedData(stagingRoot string, sourceCandidate TaskTraceDataCandidate, selectedTeam string) error {
	sourceData := sourceCandidate.DataDirectory
	stagedData, stagedTeam := filepath.Join(stagingRoot, "data"), filepath.Join(stagingRoot, "teamData")
	manifest, err := sourceBackupManifest(sourceData)
	if err != nil {
		return err
	}
	if manifest == nil {
		err = copyPersonalData(sourceData, stagedData, false)
	} else {
		err = copyDirectoryFiltered(sourceData, stagedData, nil)
	}
	if err != nil {
		return fmt.Errorf("copy old data: %w", err)
	}

	copiedCandidate, err := inspectCandidate(stagedData)
	if err != nil || copiedCandidate.Tasks != sourceCandidate.Tasks || copiedCandidate.Projects != sourceCandidate.Projects || copiedCandidate.Users != sourceCandidate.Users {
		if err != nil {
			return fmt.Errorf("verify copied data: %w", err)
		}
		return errors.New("copied database verification did not match the source")
	}

	sourceTeam := strings.TrimSpace(selectedTeam)
	if sourceTeam == "" {
		sourceTeam = sourceCandidate.TeamDataDirectory
	}
	if sourceTeam != "" {
		sourceTeam, err = resolveTeamDataDirectory(sourceData, sourceTeam)
		if err != nil {
			return fmt.Errorf("resolve old team data directory: %w", err)
		}
		if err = copyTeamData(sourceTeam, stagedTeam, manifest != nil); err != nil {
			return fmt.Errorf("copy old team data: %w", err)
		}
	} else if err = os.MkdirAll(stagedTeam, 0o700); err != nil {
		return fmt.Errorf("prepare imported team data directory: %w", err)
	}
	if _, err := countTeamShares(stagedTeam); err != nil {
		return fmt.Errorf("verify copied team data: %w", err)
	}
	if manifest != nil {
		if err := verifyBackupPayload(stagingRoot, *manifest); err != nil {
			return err
		}
		if err := dropStagedLocks(stagedTeam); err != nil {
			return err
		}
	}
	return nil
}

func inspectRecoverySource(directory string) (TaskTraceDataCandidate, error) {
	manifest, err := sourceBackupManifest(directory)
	if err != nil {
		return TaskTraceDataCandidate{}, err
	}
	if manifest != nil {
		if err := verifyBackupPayload(filepath.Dir(directory), *manifest); err != nil {
			return TaskTraceDataCandidate{}, err
		}
	}
	return inspectCandidate(directory)
}

func inspectCandidate(dataDirectory string) (TaskTraceDataCandidate, error) {
	databasePath := filepath.Join(dataDirectory, "tasktrace.db")
	info, err := os.Stat(databasePath)
	if err != nil {
		return TaskTraceDataCandidate{}, fmt.Errorf("read candidate database %s: %w", databasePath, err)
	}
	if !info.Mode().IsRegular() {
		return TaskTraceDataCandidate{}, fmt.Errorf("candidate database %s is not a file", databasePath)
	}

	engine, err := xorm.NewEngine("sqlite3", sqliteFileURI(databasePath)+"?mode=ro&_busy_timeout=2000")
	if err != nil {
		return TaskTraceDataCandidate{}, fmt.Errorf("open candidate database: %w", err)
	}
	defer engine.Close()

	counts := make([]int64, 3)
	for index, table := range []string{"tasks", "projects", "users"} {
		counts[index], err = engine.Table(table).Count()
		if err != nil {
			return TaskTraceDataCandidate{}, fmt.Errorf("inspect candidate table %s: %w", table, err)
		}
	}

	// Use the same eligibility test for detection, import, backup and
	// retention. An empty schema cannot replace the last restorable copy.
	if counts[0] == 0 && counts[1] == 0 && counts[2] == 0 {
		return TaskTraceDataCandidate{}, errors.New("the selected database does not contain TaskTrace data")
	}

	dataBase, relative := dataLayout(dataDirectory)
	teamDirectory := filepath.Join(filepath.Dir(dataBase), "teamData", relative)
	if teamInfo, teamErr := os.Stat(teamDirectory); teamErr != nil || !teamInfo.IsDir() {
		teamDirectory = ""
	}
	return TaskTraceDataCandidate{
		DataDirectory:     dataDirectory,
		TeamDataDirectory: teamDirectory,
		DatabaseSize:      info.Size(),
		ModifiedAt:        info.ModTime(),
		Tasks:             counts[0],
		Projects:          counts[1],
		Users:             counts[2],
	}, nil
}

func sqliteFileURI(path string) string {
	uri := &url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	// Windows drive letters need a leading slash; escape #, ? and spaces.
	if filepath.VolumeName(path) != "" && !strings.HasPrefix(uri.Path, "/") {
		uri.Path = "/" + uri.Path
	}
	return uri.String()
}

func resolveCandidateDirectory(path string) (string, error) {
	absolute, err := detectionRoot(path)
	if err != nil {
		return "", err
	}
	if info, statErr := os.Stat(filepath.Join(absolute, "tasktrace.db")); statErr == nil && info.Mode().IsRegular() {
		return absolute, nil
	}
	candidates, err := resolveCandidateDirectories(absolute)
	if err != nil {
		return "", err
	}
	if len(candidates) != 1 {
		return "", errors.New("检测到多份数据，请在检测结果中选择要导入的具体数据目录") //nolint:gosmopolitan // Actionable local recovery message for the Chinese desktop UI.
	}
	return candidates[0], nil
}

func knownCandidatePaths() []string {
	root := packageRoot()
	paths := []string{filepath.Join(root, "data")}
	parents := []string{filepath.Dir(root), filepath.Dir(filepath.Dir(root))}
	for _, parent := range parents {
		entries, err := os.ReadDir(parent)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() || strings.EqualFold(entry.Name(), ".local-build") || strings.EqualFold(entry.Name(), "node_modules") {
				continue
			}
			entryRoot := filepath.Join(parent, entry.Name())
			paths = append(paths,
				filepath.Join(entryRoot, "data"),
				filepath.Join(entryRoot, "TaskTrace-local", "data"),
				filepath.Join(entryRoot, "dist", "TaskTrace-local", "data"),
				filepath.Join(entryRoot, "Releases", "TaskTrace-local", "data"),
			)
		}
	}
	return paths
}

func writeImportedSettings(dataDirectory, teamDirectory, stamp string) (string, error) {
	backupSettingsMu.Lock()
	defer backupSettingsMu.Unlock()
	settingsPath := filepath.Join(packageRoot(), "tasktrace-settings.json")
	settings := map[string]any{}
	content, err := os.ReadFile(settingsPath)
	backup := ""
	if err == nil {
		if err = json.Unmarshal(content, &settings); err != nil {
			return "", fmt.Errorf("read existing TaskTrace settings: %w", err)
		}
		if settings == nil {
			return "", errors.New("invalid TaskTrace settings: expected a JSON object")
		}
		backup = filepath.Join(packageRoot(), "tasktrace-settings.backup."+stamp+".json")
		if err = os.WriteFile(backup, content, 0o600); err != nil {
			return "", fmt.Errorf("back up existing TaskTrace settings: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read existing TaskTrace settings: %w", err)
	}

	settings["dataDirectory"] = portablePath(dataDirectory)
	settings["teamDataDirectory"] = portablePath(teamDirectory)
	next, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return backup, fmt.Errorf("encode imported TaskTrace settings: %w", err)
	}
	if err = writeFileAtomic(settingsPath, next, 0o600); err != nil {
		return backup, fmt.Errorf("activate imported TaskTrace settings: %w", err)
	}
	return backup, nil
}

func portablePath(path string) string {
	relative, err := filepath.Rel(packageRoot(), path)
	if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(relative)
	}
	return filepath.ToSlash(path)
}

func canonicalDirectory(path string) (string, error) {
	absolute, err := filepath.Abs(strings.TrimSpace(path))
	if err != nil {
		return "", err
	}
	return filepath.Clean(absolute), nil
}

func samePath(left, right string) bool {
	return strings.EqualFold(filepath.Clean(left), filepath.Clean(right))
}

func packageRoot() string  { return strings.TrimSpace(os.Getenv("TASKTRACE_PACKAGE_ROOT")) }
func dataRoot() string     { return strings.TrimSpace(os.Getenv("TASKTRACE_DATA_ROOT")) }
func teamDataRoot() string { return strings.TrimSpace(os.Getenv("TASKTRACE_TEAM_ROOT")) }

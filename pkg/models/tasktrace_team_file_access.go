// SPDX-License-Identifier: AGPL-3.0-or-later

package models

import (
	"errors"
	"net/http"
	"os"
	"runtime"
	"syscall"
	"time"

	"code.vikunja.io/api/pkg/web"
)

// A Windows sharing violation is distinct from a missing/corrupt file or a real
// access denial. Never fall back to empty collaboration state for these errors.
type ErrTaskTraceTeamFileBusy struct{ cause error }

func (e ErrTaskTraceTeamFileBusy) Error() string {
	return "collaboration data file is busy: " + e.cause.Error()
}
func (e ErrTaskTraceTeamFileBusy) Unwrap() error { return e.cause }

//nolint:gosmopolitan // TaskTrace's local UI presents this actionable error in Chinese.
func (ErrTaskTraceTeamFileBusy) HTTPError() web.HTTPError {
	return web.HTTPError{HTTPCode: http.StatusServiceUnavailable, Code: 5032, Message: "协作数据文件正被其他程序占用，请稍后重试。"}
}

// Failure to read a shared manifest is not a decision to revoke permission.
// The caller can retry the same edit after repairing the network connection.
type ErrTaskTraceTeamUnavailable struct{ cause error }

func (e ErrTaskTraceTeamUnavailable) Error() string {
	return "cannot read collaboration permissions: " + e.cause.Error()
}
func (e ErrTaskTraceTeamUnavailable) Unwrap() error { return e.cause }

//nolint:gosmopolitan // The local clients display this message directly.
func (ErrTaskTraceTeamUnavailable) HTTPError() web.HTTPError {
	return web.HTTPError{HTTPCode: http.StatusServiceUnavailable, Code: 5033, Message: "无法读取 teamData 的协作权限，请检查局域网连接、共享目录及文件访问权限，恢复后再保存。"}
}

func taskTraceTeamReadFile(path string) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		data, err := os.ReadFile(path)
		if err == nil {
			return data, nil
		}
		// These numeric error codes belong to Win32, not POSIX errno values.
		busy := runtime.GOOS == "windows" && (errors.Is(err, syscall.Errno(32)) || errors.Is(err, syscall.Errno(33)))
		if !busy {
			return nil, err
		}
		if attempt >= 3 {
			return nil, ErrTaskTraceTeamFileBusy{cause: err}
		}
		time.Sleep(time.Duration(attempt+1) * 25 * time.Millisecond)
	}
}

// ERROR_ACCESS_DENIED can also indicate pending deletion. Only use this
// classification for bounded retries of file replacement and lock operations.
func taskTraceTeamTransientFileError(err error) bool {
	return runtime.GOOS == "windows" && (errors.Is(err, syscall.Errno(5)) ||
		errors.Is(err, syscall.Errno(32)) || errors.Is(err, syscall.Errno(33)))
}

// A Windows reader can allow concurrent reads but deny replacement of the
// destination until it closes. Retry the same fully written file, never
// delete the previous copy or expose a partially written replacement.
// Keep the wait short because a sync may hold the SQLite writer.
func taskTraceTeamReplaceFile(temp, destination string) error {
	delays := [...]time.Duration{20, 40, 80, 160}
	for attempt := 0; ; attempt++ {
		err := os.Rename(temp, destination)
		if attempt == len(delays) || !taskTraceTeamTransientFileError(err) {
			return err
		}
		time.Sleep(delays[attempt] * time.Millisecond)
	}
}

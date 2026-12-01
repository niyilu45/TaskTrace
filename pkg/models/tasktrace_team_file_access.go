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

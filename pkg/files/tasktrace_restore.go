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

package files

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
)

// RestoreMissing repairs a missing local blob while preserving the existing
// file record. Never replace a file that came back during the recovery.
func (f *File) RestoreMissing(source io.Reader, digest string) error {
	size := f.Size
	if size >= math.MaxInt64 {
		return errors.New("invalid file recovery size")
	}
	expected := int64(size)
	if f.ID <= 0 || len(digest) != 2*sha256.Size {
		return errors.New("invalid file recovery metadata")
	}
	if err := CheckSizeLimit(size); err != nil {
		return err
	}
	verify := func(dst io.Writer) error {
		sum := sha256.New()
		n, err := io.Copy(io.MultiWriter(dst, sum), io.LimitReader(source, expected+1))
		if err != nil {
			return err
		}
		if n != expected || hex.EncodeToString(sum.Sum(nil)) != digest {
			return errors.New("recovered attachment failed integrity check")
		}
		return nil
	}
	name := f.fileID()
	switch backend := storage.(type) {
	case *localStorage:
		temp, err := os.CreateTemp(backend.basePath, ".tasktrace-restore-*")
		if err != nil {
			return err
		}
		defer os.Remove(temp.Name())
		writeErr := verify(temp)
		closeErr := temp.Close()
		if writeErr != nil || closeErr != nil {
			return errors.Join(writeErr, closeErr)
		}
		// Linking a complete file is atomic and fails if the target exists.
		return os.Link(temp.Name(), backend.path(name))
	case *memStorage:
		var data bytes.Buffer
		if err := verify(&data); err != nil {
			return err
		}
		backend.mu.Lock()
		defer backend.mu.Unlock()
		if _, exists := backend.files[name]; exists {
			return os.ErrExist
		}
		backend.files[name] = data.Bytes()
		return nil
	default:
		return fmt.Errorf("file recovery is unsupported for storage %T", backend)
	}
}

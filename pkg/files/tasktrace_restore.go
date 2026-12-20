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
	"sync"
)

// RestoreMissing repairs a missing local blob while preserving the existing
// file record. Never replace a file that came back during the recovery.
func (f *File) RestoreMissing(source io.Reader, digest string) error {
	return f.restoreBlob(source, digest, "")
}

// RestoreDamaged replaces only the content whose SHA-256 the caller observed.
func (f *File) RestoreDamaged(source io.Reader, digest, observed string) error {
	if len(observed) != 2*sha256.Size {
		return errors.New("invalid observed attachment digest")
	}
	if _, err := hex.DecodeString(observed); err != nil {
		return fmt.Errorf("invalid observed attachment digest: %w", err)
	}
	return f.restoreBlob(source, digest, observed)
}

func (f *File) restoreBlob(source io.Reader, digest, observed string) error {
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
		if observed != "" {
			return replaceDamagedBlob(temp.Name(), backend.path(name), digest, observed)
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
		current, exists := backend.files[name]
		if observed == "" {
			if exists {
				return os.ErrExist
			}
		} else {
			if !exists {
				return os.ErrNotExist
			}
			replace, err := needsBlobReplacement(bytes.NewReader(current), int64(len(current)), digest, observed)
			if err != nil || !replace {
				return err
			}
		}
		backend.files[name] = data.Bytes()
		return nil
	default:
		return fmt.Errorf("file recovery is unsupported for storage %T", backend)
	}
}

func needsBlobReplacement(current io.Reader, size int64, digest, observed string) (bool, error) {
	sum := sha256.New()
	if _, err := io.CopyN(sum, current, size); err != nil {
		return false, fmt.Errorf("recheck local attachment: %w", err)
	}
	switch hex.EncodeToString(sum.Sum(nil)) {
	case digest:
		return false, nil
	case observed:
		return true, nil
	default:
		return false, errors.New("local attachment changed during recovery")
	}
}

// Serialize local repairs after staging so two restores cannot both commit
// against the same observed content.
var restoreDamagedMu sync.Mutex

func replaceDamagedBlob(staged, path, digest, observed string) error {
	restoreDamagedMu.Lock()
	defer restoreDamagedMu.Unlock()

	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("local attachment is not a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	opened, err := file.Stat()
	if err != nil {
		return errors.Join(err, file.Close())
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return errors.Join(errors.New("local attachment changed during recovery"), file.Close())
	}
	replace, readErr := needsBlobReplacement(file, opened.Size(), digest, observed)
	// Windows readers can prevent replacement until their handles are closed.
	if err := errors.Join(readErr, file.Close()); err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !current.Mode().IsRegular() || !os.SameFile(opened, current) ||
		opened.Size() != current.Size() || !opened.ModTime().Equal(current.ModTime()) {
		return errors.New("local attachment changed during recovery")
	}
	if !replace {
		return nil
	}
	return os.Rename(staged, path)
}

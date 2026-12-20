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
	"crypto/sha256"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"code.vikunja.io/api/pkg/utils"
	"github.com/stretchr/testify/require"
)

func TestTaskTraceRestoreMissingBlob(t *testing.T) {
	original := storage
	t.Cleanup(func() { storage = original })
	dir := t.TempDir()
	storage = newLocalStorage(dir)
	blob := &File{
		ID:   17,
		Size: 5,
	}
	file := filepath.Join(dir, "17")
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("image")))
	for _, size := range []uint64{math.MaxInt64, math.MaxUint64} {
		oversized := &File{ID: blob.ID, Size: size}
		require.ErrorContains(t, oversized.RestoreMissing(strings.NewReader("image"), sum), "invalid file recovery size")
		require.NoFileExists(t, file)
	}
	for _, corrupt := range []string{"shorter", "lost", "wrong"} {
		require.Error(t, blob.RestoreMissing(strings.NewReader(corrupt), sum))
		require.NoFileExists(t, file)
	}
	require.NoError(t, blob.RestoreMissing(strings.NewReader("image"), sum))
	different := fmt.Sprintf("%x", sha256.Sum256([]byte("other")))
	require.ErrorIs(t, blob.RestoreMissing(strings.NewReader("other"), different), os.ErrExist)
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, "image", string(data))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "temporary restore files must not accumulate")
}

// Run a deterministic local edit between two reads of the shared source.
type restoreEdit func()

func (edit restoreEdit) Read([]byte) (int, error) {
	edit()
	return 0, io.EOF
}

func TestTaskTraceRestoreDamagedBlob(t *testing.T) {
	original := storage
	t.Cleanup(func() { storage = original })
	blob := &File{
		ID:   17,
		Size: 5,
	}
	digest := utils.Sha256Hex("image")
	observed := utils.Sha256Hex("wrong")

	for _, backend := range []string{
		"local",
		"memory",
	} {
		t.Run(backend, func(t *testing.T) {
			dir := t.TempDir()
			storage = newLocalStorage(dir)
			if backend == "memory" {
				storage = newMemStorage()
			}
			checkContent := func(want string) {
				t.Helper()
				reader, err := storage.Open(blob.fileID())
				require.NoError(t, err)
				data, err := io.ReadAll(reader)
				require.NoError(t, reader.Close())
				require.NoError(t, err)
				require.Equal(t, want, string(data))
			}

			require.Error(t, blob.RestoreDamaged(strings.NewReader("image"), digest, ""))
			require.ErrorIs(t, blob.RestoreDamaged(strings.NewReader("image"), digest, observed), os.ErrNotExist)
			for _, damaged := range []string{
				"",
				"cut",
				"wrong",
				"image-extra",
			} {
				require.NoError(t, blob.Save(strings.NewReader(damaged)))
				require.NoError(t, blob.RestoreDamaged(strings.NewReader("image"), digest, utils.Sha256Hex(damaged)))
				checkContent("image")
			}
			require.NoError(t, blob.RestoreDamaged(strings.NewReader("image"), digest, observed))
			require.ErrorIs(t, blob.RestoreMissing(strings.NewReader("wrong"), observed), os.ErrExist)
			checkContent("image")

			require.NoError(t, blob.Save(strings.NewReader("wrong")))
			for _, corrupt := range []string{
				"cut",
				"other",
				"image-extra",
			} {
				require.ErrorContains(t, blob.RestoreDamaged(strings.NewReader(corrupt), digest, observed), "integrity check")
				checkContent("wrong")
			}

			source := io.MultiReader(strings.NewReader("im"), restoreEdit(func() {
				require.NoError(t, blob.Save(strings.NewReader("newer")))
			}), strings.NewReader("age"))
			require.ErrorContains(t, blob.RestoreDamaged(source, digest, observed), "changed during recovery")
			checkContent("newer")

			source = io.MultiReader(strings.NewReader("im"), restoreEdit(func() {
				require.NoError(t, storage.Remove(blob.fileID()))
			}), strings.NewReader("age"))
			require.ErrorIs(t, blob.RestoreDamaged(source, digest, utils.Sha256Hex("newer")), os.ErrNotExist)
			_, err := storage.Stat(blob.fileID())
			require.ErrorIs(t, err, os.ErrNotExist)
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			require.Empty(t, entries, "temporary restore files must not accumulate")
		})
	}
}

func TestTaskTraceRestoreDamagedRejectsNonRegularFiles(t *testing.T) {
	original := storage
	t.Cleanup(func() { storage = original })
	dir := t.TempDir()
	storage = newLocalStorage(dir)
	blob := &File{
		ID:   17,
		Size: 5,
	}
	path := filepath.Join(dir, blob.fileID())
	restore := func() error {
		return blob.RestoreDamaged(strings.NewReader("image"), utils.Sha256Hex("image"), utils.Sha256Hex("wrong"))
	}

	require.NoError(t, os.Mkdir(path, 0o700))
	require.ErrorContains(t, restore(), "not a regular file")
	require.DirExists(t, path)
	t.Run("symlink", func(t *testing.T) {
		blob.ID = 18
		link := filepath.Join(dir, blob.fileID())
		target := filepath.Join(t.TempDir(), "original")
		require.NoError(t, os.WriteFile(target, []byte("wrong"), 0o600))
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		require.ErrorContains(t, restore(), "not a regular file")
		got, err := os.Readlink(link)
		require.NoError(t, err)
		require.Equal(t, target, got)
		data, err := os.ReadFile(target)
		require.NoError(t, err)
		require.Equal(t, "wrong", string(data))
	})
	temps, err := filepath.Glob(filepath.Join(dir, ".tasktrace-restore-*"))
	require.NoError(t, err)
	require.Empty(t, temps)
}

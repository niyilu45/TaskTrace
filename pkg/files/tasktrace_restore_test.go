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
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

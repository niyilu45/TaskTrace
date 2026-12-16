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

package apiv2

import (
	"os"
	"path/filepath"
	"testing"

	"code.vikunja.io/api/pkg/utils"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/require"
)

func TestTaskTraceDraftReplaceAndRecoverInterruptedWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "draft.json")
	require.NoError(t, taskTraceDraftReplace(path, `{"progress":"first"}`))
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.JSONEq(t, `{"progress":"first"}`, string(content))

	require.NoError(t, os.Rename(path, path+".bak"))
	require.NoFileExists(t, path)
	require.NoError(t, taskTraceDraftRecover(path))
	content, err = os.ReadFile(path)
	require.NoError(t, err)
	require.JSONEq(t, `{"progress":"first"}`, string(content))

	require.NoError(t, taskTraceDraftReplace(path, `{"progress":"second"}`))
	content, err = os.ReadFile(path)
	require.NoError(t, err)
	require.JSONEq(t, `{"progress":"second"}`, string(content))
	require.NoFileExists(t, path+".bak")
}

func TestTaskTraceDraftUploadLimit(t *testing.T) {
	api, err := NewCanonicalAPI()
	require.NoError(t, err)
	write := api.OpenAPI().Paths["/tasktrace/drafts/{kind}/{task}/{key}"].Put
	require.Greater(t, write.MaxBodyBytes, int64(2*taskTraceDraftLimit))
}

func TestTaskTraceDraftConditionalWritesAndDeletes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "draft.json")
	old := `"` + utils.Sha256Hex("old") + `"`
	next := `"` + utils.Sha256Hex("new") + `"`
	require.NoError(t, taskTraceDraftPrecondition(path, "", "*", old))
	require.NoError(t, taskTraceDraftReplace(path, "old"))
	require.NoError(t, taskTraceDraftPrecondition(path, old, "", next))
	require.NoError(t, taskTraceDraftReplace(path, "new"))
	require.NoError(t, taskTraceDraftPrecondition(path, old, "", next))
	require.NoError(t, taskTraceDraftPrecondition(path, "", "", old))

	// The recovery copy must be checked before allowing a stale delete.
	require.NoError(t, os.Rename(path, path+".bak"))
	stale := func(match, noneMatch, proposed string) {
		t.Helper()
		var problem huma.StatusError
		require.ErrorAs(t, taskTraceDraftPrecondition(path, match, noneMatch, proposed), &problem)
		require.Equal(t, 412, problem.GetStatus())
	}
	stale(old, "", "")
	stale(old, "", old)
	stale("", "*", old)
	stale("", "*", "")
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "new", string(content))
	require.NoError(t, taskTraceDraftPrecondition(path, next, "", ""))
	require.NoError(t, os.Remove(path))
	require.NoError(t, taskTraceDraftPrecondition(path, next, "", ""))
	stale(next, "", old)
}

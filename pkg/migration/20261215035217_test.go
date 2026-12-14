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

package migration

import (
	"testing"

	"github.com/stretchr/testify/require"
	"xorm.io/xorm"
)

type oldTaskAttachment20261215035217 struct {
	ID     int64 `xorm:"bigint autoincr not null unique pk"`
	TaskID int64 `xorm:"bigint not null index"`
	FileID int64 `xorm:"bigint not null"`
}

func (oldTaskAttachment20261215035217) TableName() string { return "task_attachments" }

func TestTaskTraceAttachmentVisibilityUpgrade(t *testing.T) {
	x, err := xorm.NewEngine("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, x.Close()) })
	x.SetMaxOpenConns(1)
	require.NoError(t, x.Sync(oldTaskAttachment20261215035217{}))
	row := oldTaskAttachment20261215035217{ID: 8, TaskID: 91, FileID: 37}
	_, err = x.Insert(&row)
	require.NoError(t, err)
	before, err := x.DBMetas()
	require.NoError(t, err)
	require.Len(t, before, 1)
	require.NotEmpty(t, before[0].Indexes)

	for _, migration := range migrations {
		if migration.ID == "20261215035217" {
			require.NoError(t, migration.Migrate(x))
			break
		}
	}
	after, err := x.DBMetas()
	require.NoError(t, err)
	require.Len(t, after, 1)
	require.NotNil(t, after[0].GetColumn("task_trace_restricted"))
	for _, col := range before[0].ColumnsSeq() {
		require.NotNil(t, after[0].GetColumn(col))
	}
	for name, index := range before[0].Indexes {
		require.Contains(t, after[0].Indexes, name)
		require.Equal(t, index.Cols, after[0].Indexes[name].Cols)
		require.Equal(t, index.Type, after[0].Indexes[name].Type)
	}
	var existing oldTaskAttachment20261215035217
	found, err := x.ID(row.ID).Where("task_trace_restricted = ?", false).Get(&existing)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, row, existing)
}

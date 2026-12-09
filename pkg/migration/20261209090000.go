// SPDX-License-Identifier: AGPL-3.0-or-later

package migration

import (
	"src.techknowlogick.com/xormigrate"
	"xorm.io/xorm"
)

type taskCreationRequest20261209090000 struct {
	Scope       string `xorm:"varchar(64) not null pk"`
	PayloadHash string `xorm:"varchar(64) not null"`
	TaskID      int64  `xorm:"bigint not null"`
}

func (taskCreationRequest20261209090000) TableName() string { return "task_creation_requests" }

func init() {
	migrations = append(migrations, &xormigrate.Migration{
		ID:          "20261209090000",
		Description: "Record committed task creation requests for safe retries",
		Migrate: func(tx *xorm.Engine) error {
			return tx.Sync(taskCreationRequest20261209090000{}) //nolint:forbidigo // new table only
		},
		Rollback: func(_ *xorm.Engine) error { return nil },
	})
}

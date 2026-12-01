package sqlstore

import (
	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

func initializeMySQLSchema(db *gorm.DB) error {
	if err := initializeSchemaTables(db, schema.MySQL{}); err != nil {
		return err
	}
	return installMySQLRevisionTriggers(db)
}

func migrateMySQLOIDCOnly(db *gorm.DB) error {
	return migrateOIDCOnly(db, schema.MySQL{})
}

func migrateMySQLCompactSchema(db *gorm.DB) error {
	return migrateCompactSchema(db, schema.MySQL{})
}

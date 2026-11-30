package sqlstore

import (
	"fmt"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

func initializeMySQLSchema(db *gorm.DB) error {
	for _, statement := range schema.Render(schema.Tables, schema.MySQL{}) {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("%w: %s", err, statement)
		}
	}
	if err := db.Exec(`INSERT INTO instance_settings_revision (id, revision) VALUES (1, 0)
		ON DUPLICATE KEY UPDATE id = id`).Error; err != nil {
		return err
	}
	return installMySQLRevisionTriggers(db)
}

func migrateMySQLOIDCOnly(db *gorm.DB) error {
	return migrateOIDCOnly(db, schema.MySQL{})
}

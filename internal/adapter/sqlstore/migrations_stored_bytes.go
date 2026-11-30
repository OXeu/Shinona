package sqlstore

import (
	"slices"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

func migrateNetworkStoredBytes(db *gorm.DB, dialect schema.Dialect) error {
	columns, err := oidcMigrationColumns(db, "runs")
	if err != nil || slices.Contains(columns, schema.RunStoredBytes.Name) {
		return err
	}
	// Adding a stored generated column computes its value for all existing rows.
	return db.Exec("ALTER TABLE runs ADD COLUMN " + schema.RenderColumn(schema.RunStoredBytes, dialect)).Error
}

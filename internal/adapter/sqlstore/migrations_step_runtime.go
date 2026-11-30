package sqlstore

import (
	"strings"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

func migrateStepRuntimeSchema(db *gorm.DB, dialect schema.Dialect) error {
	if err := ensureCompactColumns(db, dialect, "runs", schema.RunStepColumns); err != nil {
		return err
	}
	if err := ensureStepLeaseIndex(db, dialect); err != nil {
		return err
	}
	for _, table := range []string{"run_steering_messages", "project_locks"} {
		if err := createSchemaTable(db, dialect, table, true); err != nil {
			return err
		}
	}
	return nil
}

func ensureStepLeaseIndex(db *gorm.DB, dialect schema.Dialect) error {
	name := schema.IndexName("runs", schema.RunLeaseIndex)
	columns := make([]string, 0, len(schema.RunLeaseIndex))
	for _, column := range schema.RunLeaseIndex {
		columns = append(columns, dialect.Quote(column))
	}
	index := dialect.Quote(name) + " (" + strings.Join(columns, ", ") + ")"
	if dialect.InlineIndexes() {
		var exists bool
		err := db.Raw(`SELECT EXISTS (SELECT 1 FROM information_schema.STATISTICS
			WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'runs' AND INDEX_NAME = ?)`, name).Row().Scan(&exists)
		if err != nil || exists {
			return err
		}
		return db.Exec("ALTER TABLE " + dialect.Quote("runs") + " ADD INDEX " + index).Error
	}
	return db.Exec("CREATE INDEX IF NOT EXISTS " + dialect.Quote(name) + " ON " +
		dialect.Quote("runs") + " (" + strings.Join(columns, ", ") + ")").Error
}

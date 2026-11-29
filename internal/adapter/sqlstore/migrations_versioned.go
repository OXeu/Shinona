package sqlstore

import (
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

func postgresStatements() []string {
	return schema.Render(schema.Tables, schema.Postgres{})
}

func migrateVersioned(db *gorm.DB, migrations []func(*gorm.DB) error, createTable string) error {
	if err := db.Exec(createTable).Error; err != nil {
		return err
	}
	version, err := versionedSchemaVersion(db, len(migrations))
	if err != nil || version >= len(migrations) {
		return err
	}
	for index := version; index < len(migrations); index++ {
		if err := migrations[index](db); err != nil {
			return fmt.Errorf("migration %d: %w", index+1, err)
		}
		if err := db.Exec("INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)",
			index+1, time.Now().UTC()).Error; err != nil {
			return err
		}
	}
	return nil
}

func versionedSchemaVersion(db *gorm.DB, total int) (int, error) {
	var version int
	if err := db.Raw("SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Row().Scan(&version); err != nil {
		return 0, err
	}
	if version > total {
		return 0, fmt.Errorf("unsupported schema version %d", version)
	}
	return version, nil
}

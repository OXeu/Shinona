//go:build nosqlite

package sqlstore

import (
	"testing"

	"gorm.io/gorm"
)

func resetSQLiteToV2(t *testing.T, _ *gorm.DB) {
	t.Helper()
	t.Fatal("sqlite reset called in nosqlite build")
}

func assertMigratedSchemaMatchesFresh(t *testing.T, _, _ *gorm.DB) {
	t.Helper()
}

func installSQLiteRevisionTriggersForTest(_ *gorm.DB) error {
	return nil
}

func rerunCompactMigrationForTest(db *gorm.DB) error {
	if engineOf(db) == enginePostgres {
		return migratePostgresCompactSchema(db)
	}
	return migrateMySQLCompactSchema(db)
}

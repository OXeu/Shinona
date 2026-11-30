//go:build !nosqlite

package sqlstore

import (
	"slices"
	"testing"

	"gorm.io/gorm"
)

func resetSQLiteToV2(t *testing.T, db *gorm.DB) {
	t.Helper()
	var tables []string
	if err := db.Raw(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`).
		Scan(&tables).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("PRAGMA foreign_keys = OFF").Error; err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		if err := db.Exec(`DROP TABLE IF EXISTS "` + table + `"`).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec("PRAGMA user_version = 2").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("PRAGMA foreign_keys = ON").Error; err != nil {
		t.Fatal(err)
	}
}

func assertMigratedSchemaMatchesFresh(t *testing.T, migrated, fresh *gorm.DB) {
	t.Helper()
	var left, right schemaModel
	switch engineOf(migrated) {
	case engineSQLite:
		left = inspectSQLite(t, migrated)
		right = inspectSQLite(t, fresh)
	case engineMySQL:
		var schemaA, schemaB string
		if err := migrated.Raw("SELECT DATABASE()").Row().Scan(&schemaA); err != nil {
			t.Fatal(err)
		}
		if err := fresh.Raw("SELECT DATABASE()").Row().Scan(&schemaB); err != nil {
			t.Fatal(err)
		}
		left = inspectMySQL(t, migrated, schemaA)
		right = inspectMySQL(t, fresh, schemaB)
	default:
		return
	}
	for _, name := range sortedTableNames(right) {
		other, ok := left[name]
		if !ok {
			t.Errorf("%s exists on fresh DB and not on migrated DB", name)
			continue
		}
		compareTables(t, name, right[name], other)
		if !slices.Equal(right[name].Indexes, other.Indexes) {
			t.Errorf("%s indexes differ: fresh %v, migrated %v", name, right[name].Indexes, other.Indexes)
		}
	}
	for _, name := range sortedTableNames(left) {
		if _, ok := right[name]; !ok {
			t.Errorf("%s exists on migrated DB and not on fresh DB", name)
		}
	}
}

func installSQLiteRevisionTriggersForTest(db *gorm.DB) error {
	return installSessionListRevisionTriggers(db, "")
}

func rerunCompactMigrationForTest(db *gorm.DB) error {
	switch engineOf(db) {
	case engineSQLite:
		return migrateSQLiteCompactSchema(db)
	case enginePostgres:
		return migratePostgresCompactSchema(db)
	default:
		return migrateMySQLCompactSchema(db)
	}
}

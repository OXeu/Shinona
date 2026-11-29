//go:build !nosqlite

package sqlstore

import (
	"database/sql"
	"path/filepath"
	"testing"

	"gorm.io/driver/mysql"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
	"github.com/OXeu/shinona/internal/dbtest"
)

func TestRenderedSchemasAgree(t *testing.T) {
	sqliteStore := openRenderedSQLite(t)
	mysqlStore, mysqlSchemaName := openRenderedMySQL(t)
	for _, statement := range schema.Render(schema.Tables, schema.SQLite{}) {
		if err := sqliteStore.Exec(statement).Error; err != nil {
			t.Fatalf("sqlite: %v: %s", err, statement)
		}
	}
	for _, statement := range schema.Render(schema.Tables, schema.MySQL{}) {
		if err := mysqlStore.Exec(statement).Error; err != nil {
			t.Fatalf("mysql: %v: %s", err, statement)
		}
	}
	sqliteModel := inspectSQLite(t, sqliteStore)
	mysqlModel := inspectMySQL(t, mysqlStore, mysqlSchemaName)
	for _, name := range sortedTableNames(sqliteModel) {
		other, ok := mysqlModel[name]
		if !ok {
			t.Errorf("%s exists on SQLite and not on MySQL", name)
			continue
		}
		compareTables(t, name, sqliteModel[name], other)
	}
	for _, name := range sortedTableNames(mysqlModel) {
		if _, ok := sqliteModel[name]; !ok {
			t.Errorf("%s exists on MySQL and not on SQLite", name)
		}
	}
}

func openRenderedSQLite(t *testing.T) *gorm.DB {
	t.Helper()
	pool, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "rendered.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	db, err := gorm.Open(sqlite.New(sqlite.Config{Conn: pool}), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("gorm sqlite: %v", err)
	}
	return db
}

func openRenderedMySQL(t *testing.T) (*gorm.DB, string) {
	t.Helper()
	dsn := dbtest.EngineEmptyDSN(t, dbtest.EngineMySQL)
	name, err := schemaName(dsn)
	if err != nil {
		t.Fatalf("read schema name: %v", err)
	}
	driverDSN, err := mysqlDriverDSN(dsn)
	if err != nil {
		t.Fatalf("driver DSN: %v", err)
	}
	pool, err := sql.Open("mysql", driverDSN)
	if err != nil {
		t.Fatalf("open mysql: %v", err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: pool}), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("gorm mysql: %v", err)
	}
	return db, name
}

package sqlstore

import (
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

func initializeSchemaTables(db *gorm.DB, dialect schema.Dialect) error {
	if err := execSchemaDDL(db, schema.Render(schema.Tables, dialect)); err != nil {
		return err
	}
	seed := "INSERT INTO instance_state (id, settings_revision, oidc_claimed) VALUES (?, ?, ?)"
	switch engineOf(db) {
	case engineMySQL:
		seed += " ON DUPLICATE KEY UPDATE id = id"
	case enginePostgres:
		seed += " ON CONFLICT (id) DO NOTHING"
	}
	return db.Exec(seed, 1, 0, false).Error
}

func lookupSchemaTable(name string) (schema.Table, error) {
	for _, table := range schema.Tables {
		if table.Name == name {
			return table, nil
		}
	}
	return schema.Table{}, fmt.Errorf("missing schema definition for %s", name)
}

func createSchemaTable(db *gorm.DB, dialect schema.Dialect, name string) error {
	table, err := lookupSchemaTable(name)
	if err != nil {
		return err
	}
	return execSchemaDDL(db, schema.Render([]schema.Table{table}, dialect))
}

func ensureSchemaTable(db *gorm.DB, dialect schema.Dialect, name string) error {
	table, err := lookupSchemaTable(name)
	if err != nil {
		return err
	}
	return migrateTables(db, dialect, []schema.Table{table})
}

func migrateTables(db *gorm.DB, dialect schema.Dialect, tables []schema.Table) error {
	// Network engines can retry a partially applied migration.
	statements := schema.Render(tables, dialect)
	for i, statement := range statements {
		statements[i] = ddlIfNotExists(statement)
	}
	return execSchemaDDL(db, statements)
}

func ddlIfNotExists(statement string) string {
	for _, prefix := range []string{"CREATE TABLE ", "CREATE INDEX "} {
		if rest, ok := strings.CutPrefix(statement, prefix); ok {
			return prefix + "IF NOT EXISTS " + rest
		}
	}
	return statement
}

func execSchemaDDL(db *gorm.DB, statements []string) error {
	for _, statement := range statements {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("%w: %s", err, statement)
		}
	}
	return nil
}

func tableExists(db *gorm.DB, table string) (bool, error) {
	var exists bool
	var err error
	switch engineOf(db) {
	case engineMySQL:
		err = db.Raw(`SELECT EXISTS (SELECT 1 FROM information_schema.TABLES
			WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?)`, table).Row().Scan(&exists)
	case enginePostgres:
		err = db.Raw(`SELECT to_regclass(?) IS NOT NULL`, table).Row().Scan(&exists)
	default:
		err = db.Raw(`SELECT EXISTS (SELECT 1 FROM sqlite_master
			WHERE type = 'table' AND name = ?)`, table).Row().Scan(&exists)
	}
	return exists, err
}

func tableColumns(db *gorm.DB, table string) ([]string, error) {
	var columns []string
	var err error
	switch engineOf(db) {
	case engineMySQL:
		err = db.Raw(`SELECT COLUMN_NAME FROM information_schema.COLUMNS
			WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? ORDER BY ORDINAL_POSITION`, table).
			Scan(&columns).Error
	case enginePostgres:
		err = db.Raw(`SELECT a.attname FROM pg_attribute a
			WHERE a.attrelid = to_regclass(?) AND a.attnum > 0 AND NOT a.attisdropped
			ORDER BY a.attnum`, table).
			Scan(&columns).Error
	default:
		err = db.Raw(`SELECT name FROM pragma_table_xinfo(?) ORDER BY cid`, table).
			Scan(&columns).Error
	}
	return columns, err
}

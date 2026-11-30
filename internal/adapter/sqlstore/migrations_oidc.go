package sqlstore

import (
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

var oidcBootstrapSchemaTable = schema.Table{
	Name: "oidc_bootstrap",
	Columns: []schema.Column{
		{Name: "id", Kind: schema.KindInteger, NotNull: true},
		{Name: "claimed", Kind: schema.KindBool, NotNull: true},
	},
	PrimaryKey: []string{"id"},
}

func migratePostgresOIDCOnly(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error { return migrateOIDCOnly(tx, schema.Postgres{}) })
}

func migrateOIDCOnly(db *gorm.DB, dialect schema.Dialect) error {
	// Version 1 databases could issue both kinds of login session with the
	// same cookie. Revoke them together and discard unfinished browser flows.
	for _, statement := range []string{
		"DELETE FROM login_sessions",
		"DROP TABLE IF EXISTS account_email_challenges",
		"DROP TABLE IF EXISTS oauth_flows",
	} {
		if err := db.Exec(statement).Error; err != nil {
			return err
		}
	}
	for _, legacy := range []struct{ table, key string }{
		{"instance_setting_values", "mailFrom"},
		{"instance_setting_secrets", "mailApiKey"},
	} {
		exists, err := tableExists(db, legacy.table)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if err := db.Exec("DELETE FROM "+dialect.Quote(legacy.table)+" WHERE setting_key = ?", legacy.key).Error; err != nil {
			return err
		}
	}
	if err := createSchemaTable(db, dialect, "oauth_flows", false); err != nil {
		return err
	}
	if err := removePasswordColumns(db, dialect); err != nil {
		return err
	}
	if err := createSchemaTable(db, dialect, "oidc_bootstrap", true); err != nil {
		return err
	}
	// Existing deployments retain their original administrator assignments.
	// An empty deployment starts with an unclaimed administrator grant.
	return db.Exec("INSERT INTO oidc_bootstrap (id, claimed) " +
		"SELECT 1, EXISTS (SELECT 1 FROM users) FROM (SELECT 1 AS seed) AS bootstrap_seed " +
		"WHERE NOT EXISTS (SELECT 1 FROM oidc_bootstrap)").Error
}

func removePasswordColumns(db *gorm.DB, dialect schema.Dialect) error {
	userColumns, err := oidcMigrationColumns(db, "users")
	if err != nil {
		return err
	}
	if engineOf(db) == engineSQLite && slices.Contains(userColumns, "login") {
		if err := rebuildSQLiteUsers(db, dialect); err != nil {
			return err
		}
		userColumns = nil
	}
	for _, column := range []string{"login", "password_hash"} {
		if !slices.Contains(userColumns, column) {
			continue
		}
		if err := dropOIDCLegacyColumn(db, dialect, "users", column); err != nil {
			return err
		}
	}
	sessionColumns, err := oidcMigrationColumns(db, "login_sessions")
	if err != nil || !slices.Contains(sessionColumns, "authenticated_at") {
		return err
	}
	return dropOIDCLegacyColumn(db, dialect, "login_sessions", "authenticated_at")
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

func oidcMigrationColumns(db *gorm.DB, table string) ([]string, error) {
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

func rebuildSQLiteUsers(db *gorm.DB, dialect schema.Dialect) error {
	// The original login column has an inline UNIQUE constraint. SQLite
	// requires a table rebuild to drop it. The migration connection keeps
	// foreign keys and trigger references pointed at users during the rename.
	if err := db.Exec("ALTER TABLE users RENAME TO users_before_oidc").Error; err != nil {
		return err
	}
	if err := createSchemaTable(db, dialect, "users", false); err != nil {
		return err
	}
	if err := db.Exec("INSERT INTO users (id, email, name, avatar_url, avatar_version, admin, disabled) " +
		"SELECT id, email, name, avatar_url, avatar_version, admin, disabled FROM users_before_oidc").Error; err != nil {
		return err
	}
	return db.Exec("DROP TABLE users_before_oidc").Error
}

func dropOIDCLegacyColumn(db *gorm.DB, dialect schema.Dialect, table, column string) error {
	return db.Exec("ALTER TABLE " + dialect.Quote(table) + " DROP COLUMN " + dialect.Quote(column)).Error
}

func createSchemaTable(db *gorm.DB, dialect schema.Dialect, name string, ifNotExists bool) error {
	if name == oidcBootstrapSchemaTable.Name {
		return execSchemaTable(db, oidcBootstrapSchemaTable, dialect, ifNotExists)
	}
	for _, table := range schema.Tables {
		if table.Name == name {
			return execSchemaTable(db, table, dialect, ifNotExists)
		}
	}
	return fmt.Errorf("missing schema definition for %s", name)
}

func execSchemaTable(db *gorm.DB, table schema.Table, dialect schema.Dialect, ifNotExists bool) error {
	for _, statement := range schema.Render([]schema.Table{table}, dialect) {
		if ifNotExists {
			if strings.HasPrefix(statement, "CREATE TABLE ") {
				statement = strings.Replace(statement, "CREATE TABLE ", "CREATE TABLE IF NOT EXISTS ", 1)
			} else if strings.HasPrefix(statement, "CREATE INDEX ") {
				statement = strings.Replace(statement, "CREATE INDEX ", "CREATE INDEX IF NOT EXISTS ", 1)
			}
		}
		if err := db.Exec(statement).Error; err != nil {
			return err
		}
	}
	return nil
}

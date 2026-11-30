package sqlstore

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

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
		"DELETE FROM instance_setting_values WHERE setting_key = 'mailFrom'",
		"DELETE FROM instance_setting_secrets WHERE setting_key = 'mailApiKey'",
	} {
		if err := db.Exec(statement).Error; err != nil {
			return err
		}
	}
	if err := createOIDCMigrationTable(db, dialect, "oauth_flows"); err != nil {
		return err
	}
	if err := removePasswordColumns(db, dialect); err != nil {
		return err
	}
	if err := createOIDCMigrationTable(db, dialect, "oidc_bootstrap"); err != nil {
		return err
	}
	// Existing deployments retain their original administrator assignments.
	// An empty deployment starts with an unclaimed administrator grant.
	return db.Exec("INSERT INTO oidc_bootstrap (id, claimed) " +
		"SELECT 1, EXISTS (SELECT 1 FROM users) FROM (SELECT 1 AS seed) AS bootstrap_seed " +
		"WHERE NOT EXISTS (SELECT 1 FROM oidc_bootstrap)").Error
}

func removePasswordColumns(db *gorm.DB, dialect schema.Dialect) error {
	userColumns, err := oidcMigrationColumns(db, dialect, "users")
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
	sessionColumns, err := oidcMigrationColumns(db, dialect, "login_sessions")
	if err != nil || !slices.Contains(sessionColumns, "authenticated_at") {
		return err
	}
	return dropOIDCLegacyColumn(db, dialect, "login_sessions", "authenticated_at")
}

func oidcMigrationColumns(db *gorm.DB, dialect schema.Dialect, table string) ([]string, error) {
	rows, err := db.Raw("SELECT * FROM " + dialect.Quote(table) + " LIMIT 0").Rows()
	if err != nil {
		return nil, err
	}
	columns, err := rows.Columns()
	return columns, errors.Join(err, rows.Close())
}

func rebuildSQLiteUsers(db *gorm.DB, dialect schema.Dialect) error {
	// The original login column has an inline UNIQUE constraint. SQLite
	// requires a table rebuild to drop it. The migration connection keeps
	// foreign keys and trigger references pointed at users during the rename.
	if err := db.Exec("ALTER TABLE users RENAME TO users_before_oidc").Error; err != nil {
		return err
	}
	if err := createOIDCMigrationTable(db, dialect, "users"); err != nil {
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

func createOIDCMigrationTable(db *gorm.DB, dialect schema.Dialect, name string) error {
	for _, table := range schema.Tables {
		if table.Name != name {
			continue
		}
		for _, statement := range schema.Render([]schema.Table{table}, dialect) {
			if name == "oidc_bootstrap" {
				statement = strings.Replace(statement, "CREATE TABLE ", "CREATE TABLE IF NOT EXISTS ", 1)
			}
			if err := db.Exec(statement).Error; err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("missing schema definition for %s", name)
}

//go:build !nosqlite

package sqlstore

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

var migrations = [...]func(*gorm.DB) error{
	initializeSchema,
	func(db *gorm.DB) error { return migrateOIDCOnly(db, schema.SQLite{}) },
	migrateSQLiteCompactSchema,
	func(db *gorm.DB) error { return migrateStepRuntimeSchema(db, schema.SQLite{}) },
	func(db *gorm.DB) error {
		return ensureCompactColumns(db, schema.SQLite{}, "runs", schema.RunCheckpointColumns)
	},
	migrateSQLiteStoredBytes,
	func(db *gorm.DB) error { return migratePinAgentTables(db, schema.SQLite{}) },
	func(db *gorm.DB) error { return migratePinAgentTargetTables(db, schema.SQLite{}) },
	func(db *gorm.DB) error { return migrateAutomationTables(db, schema.SQLite{}) },
	func(db *gorm.DB) error { return migrateArtifactTables(db, schema.SQLite{}) },
	func(db *gorm.DB) error { return migrateSnapshotTables(db, schema.SQLite{}) },
	func(db *gorm.DB) error { return migrateChatOpsTables(db, schema.SQLite{}) },
}

func migrateSQLiteStoredBytes(db *gorm.DB) error {
	columns, err := tableColumns(db, "runs")
	if err != nil || slices.Contains(columns, schema.RunStoredBytes.Name) {
		return err
	}
	dialect := schema.SQLite{}
	var copyColumns []string
	for _, table := range schema.Tables {
		if table.Name == "runs" {
			for _, column := range table.Columns {
				if column.Generated == "" && slices.Contains(columns, column.Name) {
					copyColumns = append(copyColumns, dialect.Quote(column.Name))
				}
			}
			break
		}
	}
	// SQLite adds stored generated columns by rebuilding the table. The
	// INSERT backfills the count and retains the run IDs referenced by child tables.
	names := strings.Join(copyColumns, ", ")
	copySQL := "INSERT INTO runs (" + names + ") SELECT " + names + " FROM runs_before_compact"
	if err := rebuildSQLiteTable(db, "runs", copySQL); err != nil {
		return err
	}
	return installSessionListRevisionTriggers(db)
}

func initializeSchema(db *gorm.DB) error {
	if err := initializeSchemaTables(db, schema.SQLite{}); err != nil {
		return err
	}
	return installSessionListRevisionTriggers(db)
}

func migrate(db *gorm.DB) error {
	return migrateTo(db, len(migrations))
}

func migrateTo(db *gorm.DB, target int) error {
	version, err := schemaVersion(db)
	if err != nil || version >= target {
		return err
	}
	return db.Connection(func(conn *gorm.DB) (err error) {
		defer func() {
			err = errors.Join(err, withoutCancelDB(conn).Exec("PRAGMA foreign_keys = ON; PRAGMA legacy_alter_table = OFF").Error)
		}()
		if err := conn.Exec("PRAGMA foreign_keys = OFF; PRAGMA legacy_alter_table = ON").Error; err != nil {
			return err
		}
		return conn.Transaction(func(tx *gorm.DB) error {
			if err := migrateSQLiteVersions(tx, target); err != nil {
				return err
			}
			return checkForeignKeys(tx)
		})
	})
}

func migrateSQLiteVersions(tx *gorm.DB, target int) error {
	version, err := schemaVersion(tx)
	if err != nil {
		return err
	}
	if version == 0 && target == len(migrations) {
		return applySQLiteMigration(tx, 0, target)
	}
	for index := version; index < target; index++ {
		if err := applySQLiteMigration(tx, index, index+1); err != nil {
			return err
		}
	}
	return nil
}

func applySQLiteMigration(tx *gorm.DB, index, version int) error {
	if err := migrations[index](tx); err != nil {
		return fmt.Errorf("SQLite migration %d: %w", index+1, err)
	}
	return tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", version)).Error
}

func checkForeignKeys(db *gorm.DB) error {
	var table, parent string
	err := db.Raw(`SELECT "table", parent FROM pragma_foreign_key_check LIMIT 1`).Row().Scan(&table, &parent)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	default:
		return fmt.Errorf("SQLite foreign key check failed: %s references a missing row in %s", table, parent)
	}
}

func schemaVersion(db *gorm.DB) (int, error) {
	var version int
	if err := db.Raw("PRAGMA user_version").Row().Scan(&version); err != nil {
		return 0, err
	}
	if version < 0 || version > len(migrations) {
		return 0, fmt.Errorf("unsupported SQLite schema version %d", version)
	}
	return version, nil
}

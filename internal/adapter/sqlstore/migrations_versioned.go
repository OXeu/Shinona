package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

const (
	mysqlMigrationLockName = "shinona_schema_migration"
	postgresMigrationLock  = int64(7349182746192837)
)

func migratePinAgentTables(db *gorm.DB, dialect schema.Dialect) error {
	return migrateTables(db, dialect, schema.PinAgentTables)
}

func migratePinAgentTargetTables(db *gorm.DB, dialect schema.Dialect) error {
	return migrateTables(db, dialect, schema.PinAgentTargetTables)
}

func migrateAutomationTables(db *gorm.DB, dialect schema.Dialect) error {
	return migrateTables(db, dialect, schema.AutomationTables)
}

func migrateArtifactTables(db *gorm.DB, dialect schema.Dialect) error {
	return migrateTables(db, dialect, schema.ArtifactTables)
}

func migrateSnapshotTables(db *gorm.DB, dialect schema.Dialect) error {
	return migrateTables(db, dialect, schema.SnapshotTables)
}

func migrateChatOpsTables(db *gorm.DB, dialect schema.Dialect) error {
	return migrateTables(db, dialect, schema.ChatOpsTables)
}

func migrateVersioned(db *gorm.DB, migrations []func(*gorm.DB) error, createTable string) error {
	return db.Connection(func(conn *gorm.DB) (err error) {
		unlock, err := acquireMigrationLock(conn)
		if err != nil {
			return err
		}
		defer func() {
			err = errors.Join(err, unlock())
		}()
		if err := conn.Exec(createTable).Error; err != nil {
			return err
		}
		version, err := versionedSchemaVersion(conn, len(migrations))
		if err != nil || version >= len(migrations) {
			return err
		}
		if version == 0 {
			if err := migrations[0](conn); err != nil {
				return fmt.Errorf("migration 1: %w", err)
			}
			return conn.Exec("INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)",
				len(migrations), time.Now().UTC()).Error
		}
		for index := version; index < len(migrations); index++ {
			if err := migrations[index](conn); err != nil {
				return fmt.Errorf("migration %d: %w", index+1, err)
			}
			if err := conn.Exec("INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)",
				index+1, time.Now().UTC()).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func acquireMigrationLock(conn *gorm.DB) (func() error, error) {
	switch engineOf(conn) {
	case engineMySQL:
		return acquireMySQLMigrationLock(conn)
	case enginePostgres:
		return acquirePostgresMigrationLock(conn)
	default:
		return func() error { return nil }, nil
	}
}

func acquireMySQLMigrationLock(conn *gorm.DB) (func() error, error) {
	var acquired sql.NullInt64
	if err := conn.Raw("SELECT GET_LOCK(?, 60)", mysqlMigrationLockName).Row().Scan(&acquired); err != nil {
		return nil, err
	}
	if !acquired.Valid || acquired.Int64 != 1 {
		return nil, fmt.Errorf("timed out waiting for MySQL migration lock %q", mysqlMigrationLockName)
	}
	return func() error {
		var released sql.NullInt64
		restore := withoutCancelDB(conn)
		if err := restore.Raw("SELECT RELEASE_LOCK(?)", mysqlMigrationLockName).Row().Scan(&released); err != nil {
			return err
		}
		if !released.Valid || released.Int64 != 1 {
			return fmt.Errorf("failed to release MySQL migration lock %q: status=%v", mysqlMigrationLockName, released)
		}
		return nil
	}, nil
}

func acquirePostgresMigrationLock(conn *gorm.DB) (func() error, error) {
	if err := conn.Exec("SELECT pg_advisory_lock(?)", postgresMigrationLock).Error; err != nil {
		return nil, err
	}
	return func() error {
		var unlocked bool
		restore := withoutCancelDB(conn)
		if err := restore.Raw("SELECT pg_advisory_unlock(?)", postgresMigrationLock).Row().Scan(&unlocked); err != nil {
			return err
		}
		if !unlocked {
			return fmt.Errorf("PostgreSQL migration lock %d was not held on unlock", postgresMigrationLock)
		}
		return nil
	}, nil
}

func withoutCancelDB(db *gorm.DB) *gorm.DB {
	ctx := db.Statement.Context
	if ctx == nil {
		ctx = context.Background()
	}
	return db.WithContext(context.WithoutCancel(ctx))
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

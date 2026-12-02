package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

const postgresScheme = "postgres://"

const postgresSchemeAlias = "postgresql://"

const postgresMigrationTable = `CREATE TABLE IF NOT EXISTS schema_migrations (
	version INT NOT NULL PRIMARY KEY,
	applied_at TIMESTAMPTZ NOT NULL
)`

func isPostgresDSN(dsn string) bool {
	return len(dsn) >= len(postgresScheme) && dsn[:len(postgresScheme)] == postgresScheme ||
		len(dsn) >= len(postgresSchemeAlias) && dsn[:len(postgresSchemeAlias)] == postgresSchemeAlias
}

func openPostgres(ctx context.Context, dsn string, storeConfig Config) (*Database, error) {
	driverDSN, err := postgresDriverDSN(dsn)
	if err != nil {
		return nil, err
	}
	pool, err := sql.Open("pgx", driverDSN)
	if err != nil {
		return nil, err
	}
	configureNetworkPool(pool, storeConfig.ReadConnections)
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{
		Logger:                 timingLogger{name: enginePostgres, Interface: logger.Default.LogMode(logger.Silent)},
		SkipDefaultTransaction: true,
	})
	if err != nil {
		return nil, errors.Join(err, pool.Close())
	}
	if err := migrateVersioned(db.WithContext(ctx), postgresMigrations, postgresMigrationTable); err != nil {
		return nil, errors.Join(err, closeDB(db))
	}
	return newDatabase(db, db, storeConfig.TranscriptCacheBytes), nil
}

var postgresMigrations = []func(*gorm.DB) error{initializePostgresSchema, migratePostgresOIDCOnly, migratePostgresCompactSchema,
	func(db *gorm.DB) error {
		return db.Transaction(func(tx *gorm.DB) error { return migrateStepRuntimeSchema(tx, schema.Postgres{}) })
	},
	func(db *gorm.DB) error {
		return ensureCompactColumns(db, schema.Postgres{}, "runs", schema.RunCheckpointColumns)
	},
	func(db *gorm.DB) error { return migrateNetworkStoredBytes(db, schema.Postgres{}) },
	func(db *gorm.DB) error { return migratePinAgentTables(db, schema.Postgres{}) },
	func(db *gorm.DB) error { return migratePinAgentTargetTables(db, schema.Postgres{}) },
	func(db *gorm.DB) error { return migrateAutomationTables(db, schema.Postgres{}) },
	func(db *gorm.DB) error { return migrateArtifactTables(db, schema.Postgres{}) },
	func(db *gorm.DB) error { return migrateSnapshotTables(db, schema.Postgres{}) },
	func(db *gorm.DB) error { return migrateChatOpsTables(db, schema.Postgres{}) },
}

func postgresDriverDSN(dsn string) (string, error) {
	parsed, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("SHINONA_DATABASE is not a valid PostgreSQL URL: %w", err)
	}
	options := parsed.Query()
	if options.Get("options") == "" {
		options.Set("options", "-c default_transaction_isolation=repeatable\\ read")
		parsed.RawQuery = options.Encode()
	}
	return parsed.String(), nil
}

func initializePostgresSchema(db *gorm.DB) error {
	if err := initializeSchemaTables(db, schema.Postgres{}); err != nil {
		return err
	}
	return installPostgresRevisionTriggers(db)
}

func migratePostgresCompactSchema(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error { return migrateCompactSchema(tx, schema.Postgres{}) })
}

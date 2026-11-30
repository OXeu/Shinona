package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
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
	pool.SetMaxOpenConns(storeConfig.ReadConnections)
	pool.SetMaxIdleConns(storeConfig.ReadConnections)
	pool.SetConnMaxLifetime(3 * time.Minute)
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

var postgresMigrations = []func(*gorm.DB) error{initializePostgresSchema, migratePostgresOIDCOnly}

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
	for _, statement := range postgresStatements() {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("%w: %s", err, statement)
		}
	}
	if err := db.Exec(`INSERT INTO instance_settings_revision (id, revision) VALUES (1, 0)
		ON CONFLICT (id) DO NOTHING`).Error; err != nil {
		return err
	}
	return installPostgresRevisionTriggers(db)
}

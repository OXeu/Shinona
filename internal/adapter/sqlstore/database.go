// Package sqlstore implements the application repositories with GORM.
package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/timing"
)

// Database owns the connection pools and the stores using them.
type Database struct {
	pools
	Accounts       *AccountStore
	Conversations  *ConversationStore
	Projects       *ProjectStore
	Settings       *SettingsStore
	E2B            *E2BStore
	PinAgents      *PinAgentStore
	Artifacts      *ArtifactStore
	Snapshots      *SnapshotStore
	stopCheckpoint func() error
	memoryKeeper   interface{ Close() error }
}

type pools struct {
	db   *gorm.DB
	read *gorm.DB
}

func newDatabase(db, read *gorm.DB, transcriptCacheBytes int) *Database {
	connections := pools{db: db, read: read}
	return &Database{
		pools:         connections,
		Accounts:      &AccountStore{pools: connections, sessions: newSessionCache()},
		Conversations: &ConversationStore{pools: connections, latest: newLatestTranscriptCache(transcriptCacheBytes)},
		Projects:      &ProjectStore{pools: connections},
		Settings:      &SettingsStore{pools: connections},
		E2B:           &E2BStore{pools: connections},
		PinAgents:     &PinAgentStore{pools: connections},
		Artifacts:     &ArtifactStore{pools: connections},
		Snapshots:     &SnapshotStore{pools: connections},
	}
}

func (d *Database) RunStores() run.ServiceStores {
	return run.ServiceStores{
		Sessions:     d.Conversations,
		Transcripts:  d.Conversations,
		Turns:        d.Conversations,
		Admission:    d.Conversations,
		Projects:     d.Projects,
		Preferences:  d.Settings,
		Steering:     d.Conversations,
		RunControl:   d.Conversations,
		Steps:        d.Conversations,
		Execution:    d.Conversations,
		ProjectLocks: d.Projects,
		Artifacts:    d.Artifacts,
		Snapshots:    d.Snapshots,
	}
}

type timingLogger struct {
	logger.Interface
	name string
}

func (l timingLogger) Trace(ctx context.Context, begin time.Time, _ func() (string, int64), _ error) {
	timing.Since(ctx, l.name, begin)
}

const MaxReadConnections = 64

type Config struct {
	// Zero selects the default for the database engine.
	ReadConnections      int
	TranscriptCacheBytes int
}

func DefaultConfig() Config {
	return Config{TranscriptCacheBytes: 32 << 20}
}

func configureNetworkPool(pool *sql.DB, connections int) {
	open, idle := 16, 8
	if connections != 0 {
		open, idle = connections, connections
	}
	pool.SetMaxOpenConns(open)
	pool.SetMaxIdleConns(idle)
	pool.SetConnMaxIdleTime(time.Minute)
	pool.SetConnMaxLifetime(3 * time.Minute)
}

func Open(ctx context.Context, dsn string) (*Database, error) {
	return OpenWithConfig(ctx, dsn, DefaultConfig())
}

// OpenWithConfig selects the engine from the DSN scheme.
func OpenWithConfig(ctx context.Context, dsn string, config Config) (*Database, error) {
	switch {
	case isMySQLDSN(dsn):
		return openMySQL(ctx, dsn, config)
	case isPostgresDSN(dsn):
		return openPostgres(ctx, dsn, config)
	default:
		return openSQLite(ctx, dsn, config)
	}
}

func (r *Database) Close() error {
	var checkpointErr, readErr, keeperErr error
	if r.stopCheckpoint != nil {
		checkpointErr = r.stopCheckpoint()
	}
	if r.read != r.db {
		readErr = closeDB(r.read)
	}
	writeErr := closeDB(r.db)
	if r.memoryKeeper != nil {
		keeperErr = r.memoryKeeper.Close()
	}
	return errors.Join(checkpointErr, readErr, writeErr, keeperErr)
}

func closeDB(db *gorm.DB) error {
	pool, err := db.DB()
	if err != nil {
		return err
	}
	return pool.Close()
}

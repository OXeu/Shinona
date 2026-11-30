//go:build !nosqlite

package sqlstore

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"strings"

	"github.com/google/uuid"
	"github.com/mattn/go-sqlite3"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// openSQLite opens the SQLite store, which owns a write pool, a read pool,
// and a checkpoint loop. In-memory databases serialize queries through one
// connection.
func openSQLite(ctx context.Context, dsn string, config Config) (*Database, error) {
	if config.ReadConnections == 0 {
		config.ReadConnections = min(max(runtime.GOMAXPROCS(0), 2), 16)
	}
	if config.ReadConnections < 1 || config.ReadConnections > MaxReadConnections {
		return nil, fmt.Errorf("SQLite read connections must be between 1 and %d", MaxReadConnections)
	}
	if config.TranscriptCacheBytes < 0 {
		return nil, errors.New("SQLite transcript cache budget must be nonnegative")
	}
	writeDSN, readDSN, err := databaseDSNs(dsn)
	if err != nil {
		return nil, err
	}
	writer := &sqliteConnector{dsn: writeDSN}
	if readDSN == "" {
		return openMemoryDatabase(ctx, writer, config.TranscriptCacheBytes)
	}
	writer.driver.ConnectHook = disableWALAutoCheckpoint
	pool := sql.OpenDB(writer)
	db, err := openGORMDB(pool, 1, engineSQLite)
	if err != nil {
		return nil, err
	}
	var journal string
	if err := db.WithContext(ctx).Raw("PRAGMA journal_mode").Row().Scan(&journal); err != nil {
		return nil, errors.Join(err, pool.Close())
	}
	if journal != "wal" {
		return nil, errors.Join(fmt.Errorf("SQLite journal mode is %q, expected WAL", journal), pool.Close())
	}
	if err := migrate(db.WithContext(ctx)); err != nil {
		return nil, errors.Join(err, pool.Close())
	}
	read, err := openGORMDB(sql.OpenDB(&sqliteConnector{dsn: readDSN}), config.ReadConnections, engineSQLite)
	if err != nil {
		return nil, errors.Join(err, pool.Close())
	}
	database := newDatabase(db, read, config.TranscriptCacheBytes)
	database.stopCheckpoint, err = startWALCheckpoint(ctx, readDSN)
	if err != nil {
		return nil, errors.Join(err, database.Close())
	}
	return database, nil
}

func openMemoryDatabase(ctx context.Context, connector *sqliteConnector, transcriptCacheBytes int) (*Database, error) {
	// A canceled transaction can cause database/sql to discard its connection.
	// Keep the shared in-memory database alive independently of the query pool.
	keeper := sql.OpenDB(connector)
	if err := keeper.PingContext(ctx); err != nil {
		return nil, errors.Join(err, keeper.Close())
	}
	pool := sql.OpenDB(connector)
	db, err := openGORMDB(pool, 1, engineSQLite)
	if err != nil {
		return nil, errors.Join(err, keeper.Close())
	}
	database := newDatabase(db, db, transcriptCacheBytes)
	database.memoryKeeper = keeper
	if err := migrate(db.WithContext(ctx)); err != nil {
		return nil, errors.Join(err, database.Close())
	}
	return database, nil
}

func databaseDSNs(filename string) (write, read string, err error) {
	path, query, _ := strings.Cut(filename, "?")
	options, err := url.ParseQuery(query)
	if err != nil {
		return "", "", err
	}
	options.Set("_busy_timeout", "5000")
	options.Del("_fk")
	options.Set("_foreign_keys", "1")
	options.Set("_ignore_check_constraints", "0")
	if path == "" || path == ":memory:" || path == "file::memory:" || options.Get("mode") == "memory" {
		// Preserve explicit shared URI names. Otherwise isolate each Open while
		// allowing the keeper and replacement query connections to see its data.
		if !strings.HasPrefix(path, "file:") || options.Get("cache") != "shared" {
			path = "file:shinona-memory-" + uuid.NewString()
		}
		options.Set("mode", "memory")
		options.Set("cache", "shared")
		return path + "?" + options.Encode(), "", nil
	}

	options.Del("_journal")
	options.Del("_sync")
	options.Set("_journal_mode", "WAL")
	options.Set("_synchronous", "NORMAL")
	options.Set("_txlock", "immediate")
	write = path + "?" + options.Encode()
	options.Del("_journal_mode")
	options.Set("_txlock", "deferred")
	options.Set("_query_only", "1")
	return write, path + "?" + options.Encode(), nil
}

func openGORMDB(pool *sql.DB, maxConnections int, engine string) (*gorm.DB, error) {
	pool.SetMaxOpenConns(maxConnections)
	pool.SetMaxIdleConns(maxConnections)
	db, err := gorm.Open(gormDialector(pool), &gorm.Config{
		Logger:                 timingLogger{name: engine, Interface: logger.Default.LogMode(logger.Silent)},
		SkipDefaultTransaction: true,
	})
	if err != nil {
		return nil, errors.Join(err, pool.Close())
	}
	return db, nil
}

// sqliteConnector keeps driver options scoped to their connection pool.
type sqliteConnector struct {
	dsn    string
	driver sqlite3.SQLiteDriver
}

func (c *sqliteConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.driver.Open(c.dsn)
}

func (c *sqliteConnector) Driver() driver.Driver {
	return &c.driver
}

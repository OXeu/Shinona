//go:build !nosqlite

package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/mattn/go-sqlite3"
)

const (
	walCheckpointInterval = 250 * time.Millisecond
	walCheckpointWarn     = 30 * time.Second
	walLargeLogPages      = 4096
	walIdleReclaimBytes   = 1 << 20
	walHeaderBytes        = 32
	walFrameHeaderBytes   = 24
)

func disableWALAutoCheckpoint(conn *sqlite3.SQLiteConn) error {
	// The threshold is per connection, including replacement writers.
	_, err := conn.Exec("PRAGMA wal_autocheckpoint = 0", nil)
	return err
}

type walCheckpoint struct {
	pool          *sql.DB
	logPath       string
	largeLogBytes int64
}

// startWALCheckpoint moves checkpoint I/O to a dedicated connection. PASSIVE
// checkpoints can make progress alongside requests and retry on the next tick.
func startWALCheckpoint(ctx context.Context, dsn string) (func() error, error) {
	checkpoint, err := openWALCheckpoint(ctx, dsn)
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		checkpoint.run(lifetime)
	}()
	return func() error {
		cancel()
		<-stopped
		return checkpoint.pool.Close()
	}, nil
}

func openWALCheckpoint(ctx context.Context, dsn string) (walCheckpoint, error) {
	path, query, _ := strings.Cut(dsn, "?")
	options, err := url.ParseQuery(query)
	if err != nil {
		return walCheckpoint{}, err
	}
	options.Del("_query_only")
	// A busy reader must not stall other requests during the fallback.
	options.Set("_busy_timeout", "0")
	pool := sql.OpenDB(&sqliteConnector{dsn: path + "?" + options.Encode()})
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(1)
	// Read SQLite's resolved filename so that URI escaping and relative paths
	// are handled the same way as in the writer pool.
	var index int
	var schema, filename string
	if err := pool.QueryRowContext(ctx, "PRAGMA database_list").Scan(&index, &schema, &filename); err != nil {
		return walCheckpoint{}, errors.Join(err, pool.Close())
	}
	var pageSize int64
	if err := pool.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil {
		return walCheckpoint{}, errors.Join(err, pool.Close())
	}
	return walCheckpoint{
		pool: pool, logPath: filename + "-wal",
		largeLogBytes: walHeaderBytes + walLargeLogPages*(pageSize+walFrameHeaderBytes),
	}, nil
}

func (checkpoint walCheckpoint) run(ctx context.Context) {
	ticker := time.NewTicker(walCheckpointInterval)
	defer ticker.Stop()
	var warnings walCheckpointWarnings
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			result := checkpoint.check(ctx)
			warnings.report(ctx, now, result)
		}
	}
}

type walCheckpointResult struct {
	busy, pages, checkpointed int
	fileBytes                 int64
	large, reclaimed          bool
	checkpointErr, statErr    error
}

func (checkpoint walCheckpoint) check(ctx context.Context) walCheckpointResult {
	var result walCheckpointResult
	result.checkpointErr = checkpoint.pool.QueryRowContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)").
		Scan(&result.busy, &result.pages, &result.checkpointed)
	// Logical pages can shrink when the writer starts a new WAL cycle
	// even though the old file allocation is still held on disk.
	info, err := os.Stat(checkpoint.logPath)
	if err == nil {
		result.fileBytes = info.Size()
	} else if !errors.Is(err, os.ErrNotExist) {
		result.statErr = err
	}
	result.large = result.checkpointErr == nil && (result.pages >= walLargeLogPages || result.fileBytes >= checkpoint.largeLogBytes)
	if result.canReclaim() {
		result.checkpointErr = checkpoint.pool.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").
			Scan(&result.busy, &result.pages, &result.checkpointed)
		result.reclaimed = result.checkpointErr == nil && result.busy == 0
	}
	return result
}

func (result walCheckpointResult) canReclaim() bool {
	return result.checkpointErr == nil && result.busy == 0 && result.pages >= 0 &&
		result.checkpointed >= result.pages && (result.large || result.fileBytes > walIdleReclaimBytes)
}

type walCheckpointWarnings struct {
	previousErr            error
	stalledSince, warnedAt time.Time
}

func (warnings *walCheckpointWarnings) report(ctx context.Context, now time.Time, result walCheckpointResult) {
	checkErr := errors.Join(result.checkpointErr, result.statErr)
	if checkErr != nil && warnings.previousErr == nil && ctx.Err() == nil {
		slog.Warn("SQLite WAL maintenance check failed", "error", checkErr)
	}
	warnings.previousErr = checkErr
	if !result.large || result.reclaimed {
		warnings.stalledSince = time.Time{}
		return
	}
	if warnings.stalledSince.IsZero() {
		warnings.stalledSince = now
	}
	if now.Sub(warnings.stalledSince) >= walCheckpointWarn && now.Sub(warnings.warnedAt) >= walCheckpointWarn {
		slog.Warn("SQLite WAL could not be reset", "file_bytes", result.fileBytes,
			"pages", result.pages, "checkpointed", result.checkpointed, "busy", result.busy, "error", result.checkpointErr)
		warnings.warnedAt = now
	}
}

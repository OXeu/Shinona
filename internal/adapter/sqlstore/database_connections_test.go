package sqlstore

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
)

func TestFileDatabaseReadsCommittedDataWhileWriting(t *testing.T) {
	dbtest.SkipUnlessSQLite(t, "the writer pool and WAL snapshots are SQLite specific")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const maxReaders = 3
	config := DefaultConfig()
	config.ReadConnections = maxReaders
	repo, err := OpenWithConfig(ctx, filepath.Join(t.TempDir(), "shinona.db"), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	writer, err := repo.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	reader, err := repo.read.DB()
	if err != nil {
		t.Fatal(err)
	}
	if writer.Stats().MaxOpenConnections != 1 || reader.Stats().MaxOpenConnections != maxReaders {
		t.Fatalf("file database limits: writer %d, reader %d", writer.Stats().MaxOpenConnections, reader.Stats().MaxOpenConnections)
	}
	seedAccounts(t, repo, "owner")
	if err := repo.Conversations.CreateSession(ctx, run.Session{ID: "session", OwnerID: "owner", Title: "before"}); err != nil {
		t.Fatal(err)
	}

	tx := repo.db.WithContext(ctx).Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	if err := tx.Model(&sessionRow{}).Where("id = ?", "session").Update("title", "after").Error; err != nil {
		t.Fatal(err)
	}
	assertTitle := func(want string) {
		t.Helper()
		list, err := repo.Conversations.SessionListSnapshot(ctx, "owner", nil, 10)
		sessions := list.Sessions
		if err != nil || len(sessions) != 1 || sessions[0].Title != want {
			t.Fatalf("expected title %q: %+v, %v", want, sessions, err)
		}
	}
	assertTitle("before")
	if err := tx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	assertTitle("after")
	if err := repo.read.WithContext(ctx).Exec("UPDATE agent_sessions SET title = 'read pool write'").Error; err == nil {
		t.Fatal("the read pool accepted a write")
	}
	for range maxReaders {
		conn, err := reader.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		var queryOnly int
		if err := conn.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); err != nil || queryOnly != 1 {
			t.Fatalf("read connection query_only = %d, %v", queryOnly, err)
		}
	}
	if got := reader.Stats().InUse; got != maxReaders {
		t.Fatalf("simultaneous read connections = %d, want %d", got, maxReaders)
	}
}

func TestMemoryDatabaseKeepsOneSharedConnection(t *testing.T) {
	dbtest.SkipUnlessSQLite(t, "shared in-memory databases are SQLite specific")
	for _, dsn := range []string{":memory:", "file::memory:", "file:configured-memory?mode=memory"} {
		t.Run(dsn, func(t *testing.T) {
			config := DefaultConfig()
			config.ReadConnections = MaxReadConnections
			repo, err := OpenWithConfig(t.Context(), dsn, config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = repo.Close() })
			reader, err := repo.read.DB()
			if err != nil {
				t.Fatal(err)
			}
			if stats := reader.Stats(); repo.db != repo.read || stats.MaxOpenConnections != 1 || repo.stopCheckpoint != nil {
				t.Fatalf("in-memory database did not share a single connection: %+v", stats)
			}
			seedAccounts(t, repo, "owner")
			if err := repo.Conversations.CreateSession(t.Context(), run.Session{ID: "session", OwnerID: "owner"}); err != nil {
				t.Fatal(err)
			}
			list, err := repo.Conversations.SessionListSnapshot(t.Context(), "owner", nil, 1)
			sessions := list.Sessions
			if err != nil || len(sessions) != 1 || sessions[0].ID != "session" {
				t.Fatalf("in-memory read did not see the write: %v, %v", sessions, err)
			}
		})
	}
}

func TestMemoryDatabaseSurvivesCanceledTransaction(t *testing.T) {
	dbtest.SkipUnlessSQLite(t, "shared in-memory databases are SQLite specific")
	for _, dsn := range []string{":memory:", "file::memory:", "file:configured-memory?mode=memory"} {
		t.Run(dsn, func(t *testing.T) {
			ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
			defer stop()
			repo, err := Open(ctx, dsn)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = repo.Close() })
			seedAccounts(t, repo, "owner")
			if err := repo.Conversations.CreateSession(ctx, run.Session{ID: "session", OwnerID: "owner", Title: "committed"}); err != nil {
				t.Fatal(err)
			}
			pool, err := repo.db.DB()
			if err != nil {
				t.Fatal(err)
			}

			txCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			tx, err := pool.BeginTx(txCtx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if _, err := tx.ExecContext(txCtx, "UPDATE agent_sessions SET title = 'canceled' WHERE id = 'session'"); err != nil {
				t.Fatal(err)
			}
			// Leave rollback to database/sql, as when a client disconnects.
			cancel()
			list, err := repo.Conversations.SessionListSnapshot(ctx, "owner", nil, 1)
			if err != nil || len(list.Sessions) != 1 || list.Sessions[0].Title != "committed" {
				t.Fatalf("committed session after automatic rollback: %+v, %v", list.Sessions, err)
			}
		})
	}
}

func TestMemoryDatabaseLifetimeAndIsolation(t *testing.T) {
	dbtest.SkipUnlessSQLite(t, "in-memory DSNs are SQLite specific")
	for _, fixture := range []struct {
		dsn    string
		shared bool
	}{
		{dsn: ""},
		{dsn: ":memory:?cache=shared"},
		{dsn: "file::memory:"},
		{dsn: "file::memory:?cache=shared", shared: true},
		{dsn: "file:private-memory?mode=memory&cache=private"},
		{dsn: "file:shared-memory?mode=memory&cache=shared", shared: true},
	} {
		t.Run(fixture.dsn, func(t *testing.T) {
			ctx := t.Context()
			open := func() *Database {
				t.Helper()
				db, err := Open(ctx, fixture.dsn)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = db.Close() })
				return db
			}
			assertSession := func(db *Database, want bool) {
				t.Helper()
				list, err := db.Conversations.SessionListSnapshot(ctx, "owner", nil, 1)
				if err != nil || (len(list.Sessions) == 1) != want {
					t.Fatalf("shared session present = %t, want %t, error = %v", len(list.Sessions) == 1, want, err)
				}
			}
			first := open()
			seedAccounts(t, first, "owner")
			if err := first.Conversations.CreateSession(ctx, run.Session{ID: "session", OwnerID: "owner"}); err != nil {
				t.Fatal(err)
			}
			second := open()
			assertSession(second, fixture.shared)
			if err := first.Close(); err != nil {
				t.Fatal(err)
			}
			assertSession(second, fixture.shared)
			if err := second.Close(); err != nil {
				t.Fatal(err)
			}
			assertSession(open(), false)
		})
	}
}

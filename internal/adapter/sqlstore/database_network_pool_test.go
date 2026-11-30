package sqlstore

import (
	"context"
	"database/sql"
	"runtime"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/dbtest"
)

func TestNetworkConnectionPoolLimits(t *testing.T) {
	if dbtest.Engine() == engineSQLite {
		t.Skip("requires a configured MySQL or PostgreSQL database")
	}
	previous := runtime.GOMAXPROCS(1)
	t.Cleanup(func() { runtime.GOMAXPROCS(previous) })
	for _, test := range []struct {
		name           string
		override, open int
		idle           int
	}{
		{name: "default", open: 16, idle: 8},
		{name: "override", override: 3, open: 3, idle: 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			config := DefaultConfig()
			if test.override != 0 {
				config.ReadConnections = test.override
			}
			repo, err := OpenWithConfig(ctx, dbtest.DSN(t), config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = repo.Close() })
			if repo.db != repo.read {
				t.Fatal("expected a shared network database pool")
			}
			pool, err := repo.db.DB()
			if err != nil {
				t.Fatal(err)
			}
			if got := pool.Stats().MaxOpenConnections; got != test.open {
				t.Fatalf("max open connections = %d, want %d", got, test.open)
			}
			var held []*sql.Conn
			defer func() {
				for _, conn := range held {
					_ = conn.Close()
				}
			}()
			for range min(test.open, test.idle+1) {
				conn, err := pool.Conn(ctx)
				if err != nil {
					t.Fatal(err)
				}
				held = append(held, conn)
			}
			for _, conn := range held {
				if err := conn.Close(); err != nil {
					t.Fatal(err)
				}
			}
			held = nil
			if got := pool.Stats().Idle; got != test.idle {
				t.Fatalf("idle connections = %d, want %d", got, test.idle)
			}
		})
	}
}

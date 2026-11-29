package dbtest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"sync"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

const PostgresDSNVariable = "SHINONA_TEST_POSTGRES_DSN"

func init() {
	if server := os.Getenv(PostgresDSNVariable); server != "" {
		Register(EnginePostgres, &postgresProvider{server: server, tests: map[testing.TB]map[string]string{}})
	}
}

type postgresProvider struct {
	server string
	mu     sync.Mutex
	tests  map[testing.TB]map[string]string
}

func (p *postgresProvider) DSN(t testing.TB, name string) string {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	names, ok := p.tests[t]
	if !ok {
		names = map[string]string{}
		p.tests[t] = names
		t.Cleanup(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			delete(p.tests, t)
		})
	}
	if dsn, ok := names[name]; ok {
		return dsn
	}
	dsn, err := p.createDatabase(t, name)
	if err != nil {
		t.Fatalf("%s: create PostgreSQL database: %v", t.Name(), err)
	}
	names[name] = dsn
	return dsn
}

func (p *postgresProvider) createDatabase(t testing.TB, name string) (string, error) {
	pool, err := sql.Open("pgx", p.server)
	if err != nil {
		return "", err
	}
	t.Cleanup(func() { _ = pool.Close() })
	database := "shinona_test_" + sanitizeSchemaPart(name) + "_" + randomSuffix()
	ctx, cancel := context.WithTimeout(t.Context(), mysqlConnectTimeout)
	defer cancel()
	if _, err := pool.ExecContext(ctx, "CREATE DATABASE "+database); err != nil {
		return "", err
	}
	t.Cleanup(func() {
		dropped, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), mysqlConnectTimeout)
		defer cancel()
		_, _ = pool.ExecContext(dropped, "DROP DATABASE IF EXISTS "+database)
	})
	return replaceDatabase(p.server, database)
}

func replaceDatabase(dsn, database string) (string, error) {
	parsed, err := url.Parse(dsn)
	if err != nil {
		return "", err
	}
	parsed.Path = "/" + database
	return parsed.String(), nil
}

func randomSuffix() string {
	suffix := make([]byte, 6)
	_, _ = rand.Read(suffix)
	return hex.EncodeToString(suffix)
}

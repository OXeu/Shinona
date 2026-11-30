package dbtest

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

const PostgresDSNVariable = "SHINONA_TEST_POSTGRES_DSN"

func init() {
	if server := os.Getenv(PostgresDSNVariable); server != "" {
		Register(EnginePostgres, &postgresProvider{server: server, shared: map[string]sharedPostgres{}, tests: map[testing.TB]map[string]string{}})
	}
}

type sharedPostgres struct {
	url      string
	driver   string
	database string
}

type postgresProvider struct {
	server string
	mu     sync.Mutex
	shared map[string]sharedPostgres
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
	database, ok := p.shared[name]
	if !ok {
		created, err := p.createDatabase(t, deterministicSchemaName(name), true)
		if err != nil {
			t.Fatalf("%s: create PostgreSQL database: %v", t.Name(), err)
		}
		p.shared[name] = created
		database = created
	}
	if err := p.clearTables(t, database); err != nil {
		t.Fatalf("%s: clear PostgreSQL database: %v", t.Name(), err)
	}
	names[name] = database.url
	return database.url
}

func (p *postgresProvider) EmptyDSN(t testing.TB, name string) string {
	t.Helper()
	database, err := p.createDatabase(t, mysqlSchemaName(name), false)
	if err != nil {
		t.Fatalf("%s: create PostgreSQL database: %v", t.Name(), err)
	}
	return database.url
}

func (p *postgresProvider) createDatabase(t testing.TB, database string, replace bool) (sharedPostgres, error) {
	pool, err := sql.Open("pgx", p.server)
	if err != nil {
		return sharedPostgres{}, err
	}
	defer func() { _ = pool.Close() }()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), createTimeout)
	defer cancel()
	if _, err := pool.ExecContext(ctx, "CREATE DATABASE "+database); err != nil {
		if !replace {
			return sharedPostgres{}, err
		}
		if _, err := pool.ExecContext(ctx, "DROP DATABASE IF EXISTS "+database); err != nil {
			return sharedPostgres{}, err
		}
		if _, err := pool.ExecContext(ctx, "CREATE DATABASE "+database); err != nil {
			return sharedPostgres{}, err
		}
	}
	if !replace {
		t.Cleanup(func() {
			dropped, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), mysqlConnectTimeout)
			defer cancel()
			dropper, err := sql.Open("pgx", p.server)
			if err != nil {
				return
			}
			defer func() { _ = dropper.Close() }()
			_, _ = dropper.ExecContext(dropped, "DROP DATABASE IF EXISTS "+database)
		})
	}
	dsn, err := replaceDatabase(p.server, database)
	if err != nil {
		return sharedPostgres{}, err
	}
	return sharedPostgres{url: dsn, driver: dsn, database: database}, nil
}

func (p *postgresProvider) clearTables(t testing.TB, database sharedPostgres) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), createTimeout)
	defer cancel()
	pool, err := sql.Open("pgx", database.driver)
	if err != nil {
		return err
	}
	defer func() { _ = pool.Close() }()
	rows, err := pool.QueryContext(ctx,
		"SELECT tablename FROM pg_tables WHERE schemaname = 'public'")
	if err != nil {
		return err
	}
	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			_ = rows.Close()
			return err
		}
		tables = append(tables, table)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	kept := make([]string, 0, len(tables))
	seed := false
	bootstrap := false
	for _, table := range tables {
		if table == migrationTable {
			continue
		}
		seed = seed || table == seedTable
		bootstrap = bootstrap || table == "oidc_bootstrap"
		kept = append(kept, table)
	}
	if len(kept) != 0 {
		if _, err := pool.ExecContext(ctx, "TRUNCATE "+strings.Join(kept, ", ")+" CASCADE"); err != nil {
			return err
		}
	}
	if bootstrap {
		if _, err := pool.ExecContext(ctx, "INSERT INTO oidc_bootstrap (id, claimed) VALUES (1, FALSE)"); err != nil {
			return err
		}
	}
	if seed {
		if _, err := pool.ExecContext(ctx, "INSERT INTO "+seedTable+" (id, revision) VALUES (1, 0)"); err != nil {
			return err
		}
	}
	return nil
}

func replaceDatabase(dsn, database string) (string, error) {
	parsed, err := url.Parse(dsn)
	if err != nil {
		return "", err
	}
	parsed.Path = "/" + database
	return parsed.String(), nil
}

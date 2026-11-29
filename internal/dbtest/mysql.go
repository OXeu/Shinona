package dbtest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
)

const MySQLDSNVariable = "SHINONA_TEST_MYSQL_DSN"

const mysqlConnectTimeout = 10 * time.Second

func init() {
	if server := os.Getenv(MySQLDSNVariable); server != "" {
		Register(EngineMySQL, &mysqlProvider{server: server, tests: map[testing.TB]map[string]string{}})
	}
}

type mysqlProvider struct {
	server string
	mu     sync.Mutex
	tests  map[testing.TB]map[string]string
}

func (p *mysqlProvider) DSN(t testing.TB, name string) string {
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
	schema, err := p.createSchema(t, name)
	if err != nil {
		t.Fatalf("%s: create MySQL database: %v", t.Name(), err)
	}
	dsn, err := mysqlURL(p.server, schema)
	if err != nil {
		t.Fatalf("%s: read %s: %v", t.Name(), MySQLDSNVariable, err)
	}
	names[name] = dsn
	return dsn
}

func (p *mysqlProvider) createSchema(t testing.TB, name string) (string, error) {
	schema := mysqlSchemaName(name)
	pool, err := sql.Open("mysql", p.server)
	if err != nil {
		return "", err
	}
	t.Cleanup(func() { _ = pool.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), mysqlConnectTimeout)
	defer cancel()
	if _, err := pool.ExecContext(ctx,
		"CREATE DATABASE `"+schema+"` CHARACTER SET utf8mb4 COLLATE utf8mb4_bin"); err != nil {
		return "", err
	}
	t.Cleanup(func() {
		dropped, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), mysqlConnectTimeout)
		defer cancel()
		_, _ = pool.ExecContext(dropped, "DROP DATABASE IF EXISTS `"+schema+"`")
	})
	return schema, nil
}

func mysqlSchemaName(name string) string {
	suffix := make([]byte, 8)
	_, _ = rand.Read(suffix)
	return "shinona_test_" + sanitizeSchemaPart(name) + "_" + hex.EncodeToString(suffix)
}

func sanitizeSchemaPart(name string) string {
	cleaned := make([]rune, 0, len(name))
	for _, symbol := range name {
		switch {
		case symbol >= 'a' && symbol <= 'z', symbol >= '0' && symbol <= '9', symbol == '_':
			cleaned = append(cleaned, symbol)
		case symbol >= 'A' && symbol <= 'Z':
			cleaned = append(cleaned, symbol-'A'+'a')
		}
	}
	if len(cleaned) == 0 {
		return "db"
	}
	if len(cleaned) > 24 {
		return string(cleaned[:24])
	}
	return string(cleaned)
}

func mysqlURL(server, schema string) (string, error) {
	config, err := mysqldriver.ParseDSN(server)
	if err != nil {
		return "", err
	}
	if config.Net != "tcp" {
		return "", fmt.Errorf("%s must use the tcp network", MySQLDSNVariable)
	}
	credentials := ""
	if config.User != "" {
		credentials = url.UserPassword(config.User, config.Passwd).String()
	}
	return "mysql://" + credentials + "@" + config.Addr + "/" + schema, nil
}

func MySQLDSN(t testing.TB) string {
	t.Helper()
	provider, ok := lookup(EngineMySQL)
	if !ok {
		t.Skipf("%s needs %s so that it can create a MySQL database", t.Name(), MySQLDSNVariable)
	}
	return provider.DSN(t, "schema")
}

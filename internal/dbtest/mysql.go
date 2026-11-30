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

const createTimeout = 120 * time.Second

func init() {
	if server := os.Getenv(MySQLDSNVariable); server != "" {
		Register(EngineMySQL, &mysqlProvider{server: server, shared: map[string]sharedDatabase{}, tests: map[testing.TB]map[string]string{}})
	}
}

type sharedDatabase struct {
	url    string
	driver string
	schema string
}

type mysqlProvider struct {
	server string
	mu     sync.Mutex
	shared map[string]sharedDatabase
	tests  map[testing.TB]map[string]string
}

func (p *mysqlProvider) DSN(t testing.TB, name string) string {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if names, ok := p.tests[t]; ok {
		if dsn, ok := names[name]; ok {
			return dsn
		}
	}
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
	database, ok := p.shared[name]
	if !ok {
		created, err := p.createDatabase(t, deterministicSchemaName(name), true)
		if err != nil {
			t.Fatalf("%s: create MySQL database: %v", t.Name(), err)
		}
		p.shared[name] = created
		database = created
	}
	if err := p.clearTables(t, database); err != nil {
		t.Fatalf("%s: clear MySQL database: %v", t.Name(), err)
	}
	names[name] = database.url
	return database.url
}

func (p *mysqlProvider) EmptyDSN(t testing.TB, name string) string {
	t.Helper()
	database, err := p.createDatabase(t, mysqlSchemaName(name), false)
	if err != nil {
		t.Fatalf("%s: create MySQL database: %v", t.Name(), err)
	}
	return database.url
}

func (p *mysqlProvider) createDatabase(t testing.TB, schema string, replace bool) (sharedDatabase, error) {
	pool, err := sql.Open("mysql", p.server)
	if err != nil {
		return sharedDatabase{}, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), createTimeout)
	defer cancel()
	defer func() { _ = pool.Close() }()
	if _, err := pool.ExecContext(ctx,
		"CREATE DATABASE `"+schema+"` CHARACTER SET utf8mb4 COLLATE utf8mb4_bin"); err != nil {
		if !replace {
			return sharedDatabase{}, err
		}
		if _, err := pool.ExecContext(ctx, "DROP DATABASE IF EXISTS `"+schema+"`"); err != nil {
			return sharedDatabase{}, err
		}
		if _, err := pool.ExecContext(ctx,
			"CREATE DATABASE `"+schema+"` CHARACTER SET utf8mb4 COLLATE utf8mb4_bin"); err != nil {
			return sharedDatabase{}, err
		}
	}
	if !replace {
		t.Cleanup(func() {
			dropped, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), mysqlConnectTimeout)
			defer cancel()
			dropper, err := sql.Open("mysql", p.server)
			if err != nil {
				return
			}
			defer func() { _ = dropper.Close() }()
			_, _ = dropper.ExecContext(dropped, "DROP DATABASE IF EXISTS `"+schema+"`")
		})
	}
	url, err := p.databaseURL(schema)
	if err != nil {
		return sharedDatabase{}, err
	}
	driver, err := p.driverDSN(schema)
	if err != nil {
		return sharedDatabase{}, err
	}
	return sharedDatabase{url: url, driver: driver, schema: schema}, nil
}

func (p *mysqlProvider) clearTables(t testing.TB, database sharedDatabase) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), createTimeout)
	defer cancel()
	pool, err := sql.Open("mysql", database.driver)
	if err != nil {
		return err
	}
	defer func() { _ = pool.Close() }()
	connection, err := pool.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = connection.Close() }()
	rows, err := connection.QueryContext(ctx,
		"SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA = ?", database.schema)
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
	if _, err := connection.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS = 0"); err != nil {
		return err
	}
	seed := false
	bootstrap := false
	for _, table := range tables {
		if table == migrationTable {
			continue
		}
		seed = seed || table == seedTable
		bootstrap = bootstrap || table == "oidc_bootstrap"
		if _, err := connection.ExecContext(ctx, "DELETE FROM `"+table+"`"); err != nil {
			return err
		}
	}
	if bootstrap {
		if _, err := connection.ExecContext(ctx, "INSERT INTO oidc_bootstrap (id, claimed) VALUES (1, FALSE)"); err != nil {
			return err
		}
	}
	if seed {
		if _, err := connection.ExecContext(ctx,
			"INSERT INTO "+seedTable+" (id, revision) VALUES (1, 0)"); err != nil {
			return err
		}
	}
	if _, err := connection.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS = 1"); err != nil {
		return err
	}
	return nil
}

func (p *mysqlProvider) databaseURL(schema string) (string, error) {
	config, err := mysqldriver.ParseDSN(p.server)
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

func (p *mysqlProvider) driverDSN(schema string) (string, error) {
	config, err := mysqldriver.ParseDSN(p.server)
	if err != nil {
		return "", err
	}
	config.DBName = schema
	return config.FormatDSN(), nil
}

func deterministicSchemaName(name string) string {
	return "shinona_test_" + processName + "_" + sanitizeSchemaPart(name)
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

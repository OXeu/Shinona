package dbtest

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const EngineVariable = "SHINONA_TEST_DATABASE"

var processName = func() string {
	name := filepath.Base(os.Args[0])
	name = strings.TrimSuffix(name, ".test")
	if name == "" || name == filepath.Base(os.Args[0]) {
		return "run"
	}
	return sanitizeSchemaPart(name)
}()

const migrationTable = "schema_migrations"

const stateTable = "instance_state"

const (
	EngineSQLite   = "sqlite"
	EngineMySQL    = "mysql"
	EnginePostgres = "postgres"
)

type Provider interface {
	DSN(t testing.TB, name string) string
	EmptyDSN(t testing.TB, name string) string
}

var (
	registryMu sync.Mutex
	registry   = map[string]Provider{}
)

func init() {
	Register(EngineSQLite, &pathProvider{tests: map[testing.TB]*testDirectory{}})
}

func Register(engine string, provider Provider) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[engine] = provider
}

func Engine() string {
	name := strings.ToLower(strings.TrimSpace(os.Getenv(EngineVariable)))
	if name != "" {
		return name
	}
	if !sqliteEngineAvailable() {
		return EngineMySQL
	}
	return EngineSQLite
}

func SQLite() bool {
	return Engine() == EngineSQLite
}

func SkipUnlessSQLite(t testing.TB, requirement string) {
	t.Helper()
	if SQLite() {
		return
	}
	t.Skipf("%s needs SQLite: %s", t.Name(), requirement)
}

func DSN(t testing.TB) string {
	t.Helper()
	return DSNNamed(t, "shinona")
}

func DSNNamed(t testing.TB, name string) string {
	t.Helper()
	engine := Engine()
	if provider, ok := lookup(engine); ok {
		return provider.DSN(t, name)
	}
	switch engine {
	case EngineMySQL:
		t.Skipf("%s needs an isolated MySQL database: no MySQL test provider is registered yet", t.Name())
	case EnginePostgres:
		t.Skipf("%s needs an isolated PostgreSQL database: set %s", t.Name(), PostgresDSNVariable)
	case EngineSQLite:
		t.Skipf("%s needs the SQLite driver, which this build leaves out; set %s", t.Name(), MySQLDSNVariable)
	default:
		t.Fatalf("%s must name a supported database engine, got %q", EngineVariable, engine)
	}
	return ""
}

// EmptyDSN allocates a fresh database for the active engine and registers its cleanup.
func EmptyDSN(t testing.TB) string {
	t.Helper()
	return EngineEmptyDSN(t, Engine())
}

func EngineEmptyDSN(t testing.TB, engine string) string {
	t.Helper()
	provider, ok := lookup(engine)
	if !ok {
		t.Skipf("%s needs a database test provider for engine %q", t.Name(), engine)
	}
	return provider.EmptyDSN(t, "schema")
}

func lookup(engine string) (Provider, bool) {
	registryMu.Lock()
	defer registryMu.Unlock()
	provider, ok := registry[engine]
	return provider, ok
}

type pathProvider struct {
	mu    sync.Mutex
	tests map[testing.TB]*testDirectory
}

type testDirectory struct {
	path  string
	names map[string]string
}

func (p *pathProvider) EmptyDSN(t testing.TB, name string) string {
	t.Helper()
	return filepath.Join(t.TempDir(), name+".db")
}

func (p *pathProvider) DSN(t testing.TB, name string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	record, ok := p.tests[t]
	if !ok {
		if p.tests == nil {
			p.tests = map[testing.TB]*testDirectory{}
		}
		record = &testDirectory{path: t.TempDir(), names: map[string]string{}}
		p.tests[t] = record
		t.Cleanup(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			delete(p.tests, t)
		})
	}
	if dsn, ok := record.names[name]; ok {
		return dsn
	}
	dsn := filepath.Join(record.path, name+".db")
	record.names[name] = dsn
	return dsn
}

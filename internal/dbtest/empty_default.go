//go:build !nosqlite

package dbtest

import "testing"

func EngineEmptyDSN(t testing.TB, engine string) string {
	t.Helper()
	provider, ok := lookup(engine)
	if !ok {
		t.Skipf("%s needs a database test provider for engine %q", t.Name(), engine)
	}
	return provider.EmptyDSN(t, "schema")
}

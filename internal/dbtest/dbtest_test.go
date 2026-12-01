//go:build !nosqlite

package dbtest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEngineDefaultsToSQLite(t *testing.T) {
	t.Setenv(EngineVariable, "")
	if engine := Engine(); engine != EngineSQLite {
		t.Fatalf("engine = %q, want %q", engine, EngineSQLite)
	}
	if !SQLite() {
		t.Fatal("the default engine is not SQLite")
	}
}

func TestEngineNormalizesTheConfiguredName(t *testing.T) {
	t.Setenv(EngineVariable, "  MySQL ")
	if engine := Engine(); engine != EngineMySQL {
		t.Fatalf("engine = %q, want %q", engine, EngineMySQL)
	}
	if SQLite() {
		t.Fatal("a configured MySQL engine reported SQLite")
	}
}

func TestDSNIsStableForOneNameAndDistinctAcrossNames(t *testing.T) {
	t.Setenv(EngineVariable, EngineSQLite)
	first := DSN(t)
	if again := DSN(t); again != first {
		t.Fatalf("repeated DSN = %q, want %q so that a test can reopen the database", again, first)
	}
	other := DSNNamed(t, "other")
	if other == first {
		t.Fatalf("two names shared the database %q", first)
	}
	if filepath.Dir(first) != filepath.Dir(other) {
		t.Fatalf("one test used two directories: %q and %q", first, other)
	}
	if _, err := os.Stat(filepath.Dir(first)); err != nil {
		t.Fatalf("stat test directory: %v", err)
	}
}

func TestDSNNamedIsolatesSubtests(t *testing.T) {
	t.Setenv(EngineVariable, EngineSQLite)
	parent := DSN(t)
	t.Run("child", func(t *testing.T) {
		if child := DSN(t); child == parent {
			t.Fatalf("the subtest shared the parent database %q", parent)
		}
	})
}

func TestEmptyDSNAllocatesFreshSQLiteFiles(t *testing.T) {
	t.Setenv(EngineVariable, EngineSQLite)
	ordinary := DSNNamed(t, "schema")
	first, second := EmptyDSN(t), EmptyDSN(t)
	if first == ordinary || second == ordinary || first == second {
		t.Fatalf("shared SQLite path: named = %q, first empty = %q, second empty = %q", ordinary, first, second)
	}
}

package sqlstore

import (
	"slices"
	"testing"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

func TestFreshStepRuntimeSchema(t *testing.T) {
	db := openRuntimeStore(t)
	assertStepRuntimeSchema(t, db.db)
}

func assertStepRuntimeSchema(t *testing.T, db *gorm.DB) {
	t.Helper()
	assertStepRuntimeVersion(t, db)
	columns, err := db.Migrator().ColumnTypes(&row{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"step_index", "lease_owner", "lease_expires_at", "stop_requested_at", "live_revision", "live_context", "checkpoint_parts",
	} {
		index := slices.IndexFunc(columns, func(column gorm.ColumnType) bool { return column.Name() == want })
		if index < 0 {
			t.Errorf("missing runtime column %s", want)
			continue
		}
		if nullable, ok := columns[index].Nullable(); ok && !nullable {
			t.Errorf("runtime column %s is required", want)
		}
	}
	for _, want := range []struct {
		model any
		table string
		index [][]string
	}{
		{&row{}, "runs", [][]string{{"status", "lease_expires_at"}}},
		{&steeringRow{}, "run_steering_messages", [][]string{{"run_id", "sequence"}, {"run_id", "delivered", "sequence"}}},
		{&projectLockRow{}, "project_locks", nil},
	} {
		if !db.Migrator().HasTable(want.model) {
			t.Errorf("missing table %s", want.table)
		}
		for _, fields := range want.index {
			name := schema.IndexName(want.table, fields)
			if !db.Migrator().HasIndex(want.model, name) {
				t.Errorf("missing v4 index %s", name)
			}
		}
	}
}

func assertStepRuntimeVersion(t *testing.T, db *gorm.DB) {
	t.Helper()
	const latest = 12
	if engineOf(db) == engineSQLite {
		var version int
		if err := db.Raw("PRAGMA user_version").Row().Scan(&version); err != nil || version != latest {
			t.Fatalf("SQLite runtime schema version: %d, %v", version, err)
		}
		return
	}
	if version, err := versionedSchemaVersion(db, latest); err != nil || version != latest {
		t.Fatalf("runtime schema version: %d, %v", version, err)
	}
}

func assertPostgresStepRuntimeMatchesFresh(t *testing.T, migrated, fresh *gorm.DB) {
	t.Helper()
	type entry struct {
		TableName  string
		Name       string
		Definition string
	}
	const tables = "('runs', 'run_steering_messages', 'project_locks')"
	inspect := func(db *gorm.DB) []entry {
		t.Helper()
		var entries []entry
		err := db.Raw(`SELECT table_name, column_name AS name,
				concat(data_type, '/', is_nullable, '/', character_maximum_length) AS definition
			FROM information_schema.columns WHERE table_schema = current_schema() AND table_name IN ` + tables + `
			UNION ALL
			SELECT tablename, indexname, indexdef
			FROM pg_indexes WHERE schemaname = current_schema() AND tablename IN ` + tables + `
			UNION ALL
			SELECT c.relname, p.conname, pg_get_constraintdef(p.oid)
			FROM pg_constraint p JOIN pg_class c ON c.oid = p.conrelid
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = current_schema() AND c.relname IN ` + tables + `
			ORDER BY table_name, name, definition`).Scan(&entries).Error
		if err != nil {
			t.Fatal(err)
		}
		return entries
	}
	got, want := inspect(migrated), inspect(fresh)
	if !slices.Equal(got, want) {
		t.Fatalf("PostgreSQL runtime schema differs after migration\nmigrated: %v\nfresh: %v", got, want)
	}
}

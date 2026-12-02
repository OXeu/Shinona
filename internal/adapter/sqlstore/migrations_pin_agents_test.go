package sqlstore

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
	"github.com/OXeu/shinona/internal/dbtest"
)

func TestPinAgentVersion7Migration(t *testing.T) {
	ctx := t.Context()
	dsn := dbtest.EmptyDSN(t)
	tables := slices.Concat(schema.PinAgentTables, schema.PinAgentTargetTables)
	preparePinAgentMigration(t, dsn, 6, tables, func(old *Database) {
		seedAccounts(t, old, pinOwner)
		newSession(t, old, pinOwner, "legacy")
	})
	migrated := openPinStore(t, dsn)
	assertStepRuntimeVersion(t, migrated.db)
	assertMigratedPinAgentTables(t, migrated.db, tables)
	oldState, err := migrated.Conversations.TranscriptState(ctx, pinOwner, "legacy")
	if err != nil || oldState == nil {
		t.Fatalf("existing session lost: %+v, %v", oldState, err)
	}
}

func TestPinAgentVersion8Migration(t *testing.T) {
	dsn := dbtest.EmptyDSN(t)
	var sourceID string
	preparePinAgentMigration(t, dsn, 7, schema.PinAgentTargetTables, func(old *Database) {
		sourceID = createTestPin(t, old).ID
		createTargetTestPin(t, old.PinAgents, pinOwner, "legacy-target")
	})
	migrated := openPinStore(t, dsn)
	assertStepRuntimeVersion(t, migrated.db)
	assertMigratedPinAgentTables(t, migrated.db, schema.PinAgentTargetTables)
	assertTargetIDs(t, migrated.PinAgents, sourceID)
	if err := migrated.PinAgents.SetA2ATargetAgent(t.Context(), pinOwner, sourceID, "legacy-target", true); err != nil {
		t.Fatal(err)
	}
	assertTargetIDs(t, migrated.PinAgents, sourceID, "legacy-target")
}

func assertMigratedPinAgentTables(t *testing.T, db *gorm.DB, tables []schema.Table) {
	t.Helper()
	for _, table := range tables {
		if !db.Migrator().HasTable(table.Name) {
			t.Errorf("migration did not create %s", table.Name)
		}
		for _, fields := range table.Indexes {
			if name := schema.IndexName(table.Name, fields); !db.Migrator().HasIndex(table.Name, name) {
				t.Errorf("migration did not create %s", name)
			}
		}
	}
}

func preparePinAgentMigration(t *testing.T, dsn string, version int, tables []schema.Table, seed func(*Database)) {
	t.Helper()
	old, err := Open(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := old.Close(); err != nil {
			t.Fatal(err)
		}
	}()
	seed(old)
	for _, table := range slices.Backward(tables) {
		if err := old.db.Exec("DROP TABLE " + table.Name).Error; err != nil {
			t.Fatal(err)
		}
	}
	if engineOf(old.db) == engineSQLite {
		if err := old.db.Exec(fmt.Sprintf("PRAGMA user_version = %d", version)).Error; err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := old.db.Exec("DELETE FROM schema_migrations WHERE version >= ?", version).Error; err != nil {
		t.Fatal(err)
	}
	if err := old.db.Exec("INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)", version, time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
}

package sqlstore

import (
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
	"github.com/OXeu/shinona/internal/dbtest"
)

func TestPinAgentVersion7Migration(t *testing.T) {
	ctx := t.Context()
	dsn := dbtest.EmptyDSN(t)
	preparePinAgentVersion6(t, dsn)
	migrated := openPinStore(t, dsn)
	assertStepRuntimeVersion(t, migrated.db)
	for _, table := range schema.PinAgentTables {
		if !migrated.db.Migrator().HasTable(table.Name) {
			t.Errorf("version 7 did not create %s", table.Name)
		}
		for _, fields := range table.Indexes {
			if name := schema.IndexName(table.Name, fields); !migrated.db.Migrator().HasIndex(table.Name, name) {
				t.Errorf("version 7 did not create %s", name)
			}
		}
	}
	oldState, err := migrated.Conversations.TranscriptState(ctx, pinOwner, "legacy")
	if err != nil || oldState == nil {
		t.Fatalf("existing session lost: %+v, %v", oldState, err)
	}
}

func preparePinAgentVersion6(t *testing.T, dsn string) {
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
	seedAccounts(t, old, pinOwner)
	newSession(t, old, pinOwner, "legacy")
	for i := len(schema.PinAgentTables) - 1; i >= 0; i-- {
		if err := old.db.Exec("DROP TABLE " + schema.PinAgentTables[i].Name).Error; err != nil {
			t.Fatal(err)
		}
	}
	if engineOf(old.db) == engineSQLite {
		if err := old.db.Exec("PRAGMA user_version = 6").Error; err != nil {
			t.Fatal(err)
		}
		return
	}
	// An upgraded database may record both versions 6 and 7.
	const recordVersion6 = "INSERT INTO schema_migrations (version, applied_at) VALUES (6, ?)"
	now := time.Now().UTC()
	if err := old.db.Exec(recordVersion6, now).Error; err != nil {
		t.Fatal(err)
	}
	if err := old.db.Exec("DELETE FROM schema_migrations WHERE version >= 6").Error; err != nil {
		t.Fatal(err)
	}
	if err := old.db.Exec(recordVersion6, now).Error; err != nil {
		t.Fatal(err)
	}
}

package sqlstore

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
)

func TestSnapshotStoreRoundTrip(t *testing.T) {
	ctx := t.Context()
	db := openRuntimeStore(t)
	seedAccounts(t, db, "author", "other")
	store := db.RunStores().Snapshots
	first := run.SandboxSnapshot{
		OwnerID: "author", ProjectID: "", Provider: "ssh:server", Name: strings.Repeat("界", run.MaxSnapshotNameRunes),
		Description: strings.Repeat("界", run.MaxSnapshotDescRunes), TemplateRef: "shinona-snapshot:tag", SourceSandboxID: "box",
		SizeBytes: 5 << 30, CreatedAt: time.Unix(1_750_000_000, 123456789).UTC(),
	}
	stored, err := store.CreateSnapshot(ctx, first)
	if err != nil || stored.ID == "" {
		t.Fatalf("create = %+v, %v", stored, err)
	}
	first.ID = stored.ID
	first.CreatedAt = first.CreatedAt.Truncate(time.Microsecond)
	if !stored.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("created timestamp = %v, want %v", stored.CreatedAt, first.CreatedAt)
	}
	second, err := store.CreateSnapshot(ctx, run.SandboxSnapshot{
		OwnerID: "author", ProjectID: "project", Name: "Second", Provider: "e2b", TemplateRef: "team/snap:default", SourceSandboxID: "box",
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.GetSnapshot(ctx, "author", first.ID)
	if err != nil || !got.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("get = %+v, %v", got, err)
	}
	got.CreatedAt = got.CreatedAt.UTC()
	if got != first {
		t.Fatalf("stored record = %+v, want %+v", got, first)
	}
	if list, err := store.ListSnapshots(ctx, "author"); err != nil || len(list) != 2 || list[0].ID != second.ID || list[1].ID != first.ID {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if list, err := store.ListSnapshots(ctx, "other"); err != nil || len(list) != 0 {
		t.Fatalf("other account list = %+v, %v", list, err)
	}
	if _, err := store.GetSnapshot(ctx, "other", first.ID); !errors.Is(err, run.ErrSnapshotNotFound) {
		t.Fatalf("other account get = %v", err)
	}
	if err := store.DeleteSnapshot(ctx, "other", first.ID); !errors.Is(err, run.ErrSnapshotNotFound) {
		t.Fatalf("other account delete = %v", err)
	}
	if err := store.DeleteSnapshot(ctx, "author", first.ID); err != nil {
		t.Fatal(err)
	}
	if count, err := store.CountSnapshots(ctx, "author"); err != nil || count != 1 {
		t.Fatalf("count after delete = %d, %v", count, err)
	}
	if err := db.db.WithContext(ctx).Delete(&userRow{}, "id = ?", "author").Error; err != nil {
		t.Fatal(err)
	}
	if count, err := store.CountSnapshots(ctx, "author"); err != nil || count != 0 {
		t.Fatalf("count after account deletion = %d, %v", count, err)
	}
}

func TestSnapshotStoreEnforcesQuotaAcrossConnections(t *testing.T) {
	ctx := t.Context()
	dsn := dbtest.DSN(t)
	first, second := openPinStore(t, dsn), openPinStore(t, dsn)
	seedAccounts(t, first, "owner", "other")
	snap := run.SandboxSnapshot{OwnerID: "owner", Name: "Capture", Provider: "e2b", TemplateRef: "snapshot", SourceSandboxID: "box"}
	for range run.MaxSnapshotsPerAccount - 1 {
		if _, err := first.Snapshots.CreateSnapshot(ctx, snap); err != nil {
			t.Fatal(err)
		}
	}

	var workers sync.WaitGroup
	start, results := make(chan struct{}), make(chan error, 2)
	for _, store := range []*SnapshotStore{first.Snapshots, second.Snapshots} {
		workers.Go(func() {
			<-start
			_, err := store.CreateSnapshot(ctx, snap)
			results <- err
		})
	}
	close(start)
	workers.Wait()
	close(results)
	rejected := 0
	for err := range results {
		if errors.Is(err, run.ErrSnapshotQuota) {
			rejected++
		} else if err != nil {
			t.Fatal(err)
		}
	}
	count, err := first.Snapshots.CountSnapshots(ctx, "owner")
	if err != nil || count != run.MaxSnapshotsPerAccount || rejected != 1 {
		t.Fatalf("quota race: count = %d, rejected = %d, err = %v", count, rejected, err)
	}
	snap.OwnerID = "other"
	if _, err := second.Snapshots.CreateSnapshot(ctx, snap); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotVersion11Migration(t *testing.T) {
	dsn := dbtest.EmptyDSN(t)
	preparePinAgentMigration(t, dsn, 10, schema.SnapshotTables, func(old *Database) {
		seedAccounts(t, old, "owner")
		newSession(t, old, "owner", "existing-session")
	})
	db := openPinStore(t, dsn)
	assertStepRuntimeVersion(t, db.db)
	assertMigratedPinAgentTables(t, db.db, schema.SnapshotTables)
	oldState, err := db.Conversations.TranscriptState(t.Context(), "owner", "existing-session")
	if err != nil || oldState == nil {
		t.Fatalf("migration lost an existing session: %+v, %v", oldState, err)
	}
	created, err := db.Snapshots.CreateSnapshot(t.Context(), run.SandboxSnapshot{
		OwnerID: "owner", Name: "After migration", Provider: "ssh", TemplateRef: "shinona-snapshot:tag", SourceSandboxID: "box",
	})
	if err != nil || created.ID == "" || created.CreatedAt.IsZero() {
		t.Fatalf("create after migration = %+v, %v", created, err)
	}
}

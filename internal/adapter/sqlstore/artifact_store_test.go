package sqlstore

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
)

func TestArtifactStoreRoundTrip(t *testing.T) {
	ctx := t.Context()
	db := openRuntimeStore(t)
	seedAccounts(t, db, "author", "other")
	newSession(t, db, "author", "report-session")
	newSession(t, db, "other", "other-session")
	service := run.NewService(db.RunStores(), nil, nil, nil, nil, run.DefaultWorkspaceTimeouts())
	data := bytes.Repeat([]byte{0, 0xff, 0x80, '\n'}, run.MaxPersistedArtifactBytes/4)
	item := run.Artifact{
		OwnerID: "author", SessionID: "report-session", TurnID: "report-turn",
		Path: "out/report.bin", Name: "report.bin", MediaType: "application/octet-stream",
		SizeBytes: int64(len(data)), Persisted: true, Summary: "A binary report",
		CreatedAt: time.Unix(1_750_000_000, 0).UTC(),
	}
	stored, err := service.CreateArtifact(ctx, item, data)
	if err != nil || stored.ID == "" {
		t.Fatalf("create = %+v, %v", stored, err)
	}
	item.ID = stored.ID
	got, body, err := service.GetArtifact(ctx, "author", item.ID)
	if err != nil || !sameArtifact(got, item) || !bytes.Equal(body, data) {
		t.Fatalf("get = %+v, %d bytes, %v", got, len(body), err)
	}
	live := item
	live.ID, live.Path, live.Name, live.Persisted = "live", "out/live.bin", "live.bin", false
	live.SizeBytes++
	live.CreatedAt = live.CreatedAt.Add(time.Second)
	if _, err := db.Artifacts.CreateArtifact(ctx, live, nil); err != nil {
		t.Fatal(err)
	}
	if got, body, err := service.GetArtifact(ctx, "author", live.ID); err != nil || !sameArtifact(got, live) || body != nil {
		t.Fatalf("live get = %+v, %d bytes, %v", got, len(body), err)
	}
	for _, list := range []struct {
		by string
		id string
		fn func(owner, id string) ([]run.Artifact, error)
	}{
		{"session", item.SessionID, func(owner, id string) ([]run.Artifact, error) { return service.ListSessionArtifacts(ctx, owner, id) }},
		{"turn", item.TurnID, func(owner, id string) ([]run.Artifact, error) { return service.ListTurnArtifacts(ctx, owner, id) }},
	} {
		if got, err := list.fn("author", list.id); err != nil || len(got) != 2 || !sameArtifact(got[0], live) || !sameArtifact(got[1], item) {
			t.Errorf("list by %s = %+v, %v", list.by, got, err)
		}
		if got, err := list.fn("other", list.id); err != nil || len(got) != 0 {
			t.Errorf("other owner's list by %s = %+v, %v", list.by, got, err)
		}
	}
	if _, _, err := service.GetArtifact(ctx, "other", item.ID); !errors.Is(err, run.ErrArtifactNotFound) {
		t.Errorf("other owner's get error = %v", err)
	}
	if err := db.Artifacts.DeleteArtifact(ctx, "other", item.ID); !errors.Is(err, run.ErrArtifactNotFound) {
		t.Errorf("other owner's delete error = %v", err)
	}
	live.ID, live.SessionID = "cross-owner", "other-session"
	if _, err := db.Artifacts.CreateArtifact(ctx, live, nil); !errors.Is(err, run.ErrArtifactNotFound) {
		t.Errorf("cross-owner session link error = %v", err)
	}
	if _, err := db.Artifacts.CreateArtifact(ctx, item, data[:1]); !errors.Is(err, run.ErrArtifactInvalid) {
		t.Errorf("mismatched size error = %v", err)
	}
	if err := db.Artifacts.DeleteArtifact(ctx, "author", item.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.GetArtifact(ctx, "author", item.ID); !errors.Is(err, run.ErrArtifactNotFound) {
		t.Errorf("deleted artifact error = %v", err)
	}
	if err := db.db.WithContext(ctx).Exec("DELETE FROM agent_sessions WHERE id = ?", item.SessionID).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.GetArtifact(ctx, "author", "live"); !errors.Is(err, run.ErrArtifactNotFound) {
		t.Errorf("session cascade error = %v", err)
	}
}

func sameArtifact(got, want run.Artifact) bool {
	if !got.CreatedAt.Equal(want.CreatedAt) {
		return false
	}
	got.CreatedAt = want.CreatedAt
	return got == want
}

func TestArtifactVersion10Migration(t *testing.T) {
	dsn := dbtest.EmptyDSN(t)
	preparePinAgentMigration(t, dsn, 9, schema.ArtifactTables, func(old *Database) {
		seedAccounts(t, old, "owner")
		newSession(t, old, "owner", "existing-session")
	})
	db := openPinStore(t, dsn)
	assertStepRuntimeVersion(t, db.db)
	assertMigratedPinAgentTables(t, db.db, schema.ArtifactTables)
	item, err := db.Artifacts.CreateArtifact(t.Context(), run.Artifact{
		OwnerID: "owner", SessionID: "existing-session", TurnID: "turn",
		Path: "empty.txt", Name: "empty.txt", MediaType: "text/plain", Persisted: true,
	}, []byte{})
	if err != nil || !item.Persisted || item.CreatedAt.IsZero() {
		t.Fatalf("create after migration = %+v, %v", item, err)
	}
	got, body, err := db.Artifacts.GetArtifact(t.Context(), item.OwnerID, item.ID)
	if err != nil || !got.Persisted || len(body) != 0 {
		t.Fatalf("empty persisted artifact = %+v, %d bytes, %v", got, len(body), err)
	}
}

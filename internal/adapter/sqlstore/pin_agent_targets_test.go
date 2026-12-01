package sqlstore

import (
	"errors"
	"slices"
	"testing"

	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/pinagent"
)

func TestPinAgentA2ATargets(t *testing.T) {
	ctx := t.Context()
	db := openPinStore(t, dbtest.DSN(t))
	source := createTestPin(t, db)
	store := db.PinAgents
	createTargetTestPin(t, store, pinOwner, "z-target")
	createTargetTestPin(t, store, pinOwner, "a-target")
	createTargetTestPin(t, store, otherPinOwner, "other")
	assertTargetIDs(t, store, source.ID)

	for _, invalid := range []struct {
		source, target string
		err            error
	}{
		{source.ID, source.ID, pinagent.ErrInvalid},
		{source.ID, "missing", pinagent.ErrNotFound},
		{"missing", "a-target", pinagent.ErrNotFound},
		{source.ID, "other", pinagent.ErrNotFound},
	} {
		for _, enabled := range []bool{true, false} {
			err := store.SetA2ATargetAgent(ctx, pinOwner, invalid.source, invalid.target, enabled)
			if !errors.Is(err, invalid.err) {
				t.Errorf("set %s -> %s to %v: got %v, want %v", invalid.source, invalid.target, enabled, err, invalid.err)
			}
		}
	}

	for _, id := range []string{"z-target", "a-target", "a-target"} {
		if err := store.SetA2ATargetAgent(ctx, pinOwner, source.ID, id, true); err != nil {
			t.Fatal(err)
		}
	}
	assertTargetIDs(t, store, source.ID, "a-target", "z-target")
	assertTargetIDs(t, store, "a-target")

	for range 2 {
		if err := store.SetA2ATargetAgent(ctx, pinOwner, source.ID, "z-target", false); err != nil {
			t.Fatal(err)
		}
	}
	assertTargetIDs(t, store, source.ID, "a-target")
	if err := store.DeletePinAgent(ctx, pinOwner, "a-target"); err != nil {
		t.Fatal(err)
	}
	assertTargetIDs(t, store, source.ID)
}

func createTargetTestPin(t *testing.T, store *PinAgentStore, owner, id string) {
	t.Helper()
	if _, err := store.CreatePinAgent(t.Context(), pinagent.Agent{
		ID: id, OwnerID: owner, SessionID: "session-" + id, Name: id,
	}); err != nil {
		t.Fatal(err)
	}
}

func assertTargetIDs(t *testing.T, store *PinAgentStore, source string, want ...string) {
	t.Helper()
	ids, err := store.ListA2ATargetAgentIDs(t.Context(), pinOwner, source)
	if err != nil || !slices.Equal(ids, want) {
		t.Fatalf("targets for %s: got %v (%v), want %v", source, ids, err, want)
	}
}

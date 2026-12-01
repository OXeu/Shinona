package run

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAccountDeletedStopsOnlyOwnedWork(t *testing.T) {
	controls := &Controls{}
	ownedCtx, cancelOwned := context.WithCancel(t.Context())
	t.Cleanup(cancelOwned)
	owned := controls.register(Run{ID: "owned-turn", OwnerID: "owner", SessionID: "session"}, ownedCtx, cancelOwned)
	otherCtx, cancelOther := context.WithCancel(t.Context())
	t.Cleanup(cancelOther)
	other := controls.register(Run{ID: "other-turn", OwnerID: "other", SessionID: "session"}, otherCtx, cancelOther)

	control := controlCalls{account: func(context.Context, string, time.Time) error { return nil }}
	service := &Service{stores: ServiceStores{RunControl: control}, controls: controls}
	service.AccountDeleted("owner")
	if !owned.stopping || !errors.Is(owned.ctx.Err(), context.Canceled) {
		t.Fatalf("deleted account's active turn: stopping=%t, context error=%v", owned.stopping, owned.ctx.Err())
	}
	if other.stopping || other.ctx.Err() != nil {
		t.Fatalf("other account's active turn: stopping=%t, context error=%v", other.stopping, other.ctx.Err())
	}
}

package sqlstore

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/pinagent"
)

func createPinWebhook(
	t *testing.T, store *PinAgentStore, agent pinagent.Agent, id string, expiresAt *time.Time, maxCalls int64,
) pinagent.Webhook {
	t.Helper()
	_, hash := pinagent.GenerateToken("hook_")
	hook, err := store.CreateWebhook(t.Context(), pinagent.Webhook{
		ID: id, OwnerID: agent.OwnerID, PinAgentID: agent.ID, Name: "Incoming", TokenHash: hash,
		SecretMode: "header", Secret: "secret", ExpiresAt: expiresAt, MaxCalls: maxCalls,
	})
	if err != nil {
		t.Fatal(err)
	}
	return hook
}

func TestPinAgentWebhookConsumption(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	agent := createTestPin(t, db)
	ctx := t.Context()
	store := db.PinAgents
	now := time.Now().UTC().Truncate(time.Microsecond)
	hook := createPinWebhook(t, store, agent, "limited", nil, 2)
	list, err := store.ListWebhooks(ctx, otherPinOwner, agent.ID)
	if err != nil || len(list) != 0 {
		t.Fatalf("cross-owner webhooks: %+v, %v", list, err)
	}
	if err := store.DeleteWebhook(ctx, otherPinOwner, hook.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-owner delete: %v", err)
	}
	duplicate := hook
	duplicate.ID = "duplicate"
	if _, err := store.CreateWebhook(ctx, duplicate); !errors.Is(err, pinagent.ErrConflict) {
		t.Fatalf("duplicate webhook token: %v", err)
	}
	got, err := store.ConsumeWebhookCall(ctx, hook.TokenHash, now)
	if err != nil || got.Destroyed || got.Webhook.CallCount != 1 || got.Webhook.LastTriggeredAt == nil ||
		!got.Webhook.LastTriggeredAt.Equal(now) || !got.Webhook.UpdatedAt.Equal(now) {
		t.Fatalf("first consumption: %+v, %v", got, err)
	}
	loaded, err := store.GetWebhookByTokenHash(ctx, hook.TokenHash)
	if err != nil || loaded.ID != hook.ID || loaded.CallCount != 1 {
		t.Fatalf("stored webhook: %+v, %v", loaded, err)
	}
	hook.Name, hook.TokenHash = "Renamed", "untrusted-hash"
	updated, err := store.UpdateWebhook(ctx, hook)
	if err != nil || updated.Name != hook.Name || updated.CallCount != 1 || updated.TokenHash != loaded.TokenHash {
		t.Fatalf("updated webhook: %+v, %v", updated, err)
	}
	_, hash := pinagent.GenerateToken("hook_")
	const secret = "rotated-secret"
	rotated, err := store.RotateWebhook(ctx, pinOwner, hook.ID, hash, secret)
	if err != nil || rotated.TokenHash != hash || rotated.Secret != secret || rotated.CallCount != 1 {
		t.Fatalf("rotated webhook: %+v, %v", rotated, err)
	}
	updated, err = store.UpdateWebhook(ctx, hook)
	if err != nil || updated.TokenHash != hash || updated.Secret != secret {
		t.Fatalf("updating webhook metadata overwrote rotated credentials: %+v, %v", updated, err)
	}
	if _, err := store.GetWebhookByTokenHash(ctx, loaded.TokenHash); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("old token still resolved: %v", err)
	}
	got, err = store.ConsumeWebhookCall(ctx, hash, now.Add(time.Second))
	if err != nil || !got.Destroyed || got.DestroyReason != "call_limit_reached" || got.Webhook.CallCount != 2 {
		t.Fatalf("final consumption: %+v, %v", got, err)
	}
	if _, err := store.ConsumeWebhookCall(ctx, hash, now); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("removed webhook still consumable: %v", err)
	}
}

func TestPinAgentWebhookExpiration(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	agent := createTestPin(t, db)
	ctx := t.Context()
	store := db.PinAgents
	now := time.Now().UTC().Truncate(time.Microsecond)
	direct := createPinWebhook(t, store, agent, "direct", &now, 0)
	got, err := store.ConsumeWebhookCall(ctx, direct.TokenHash, now)
	if !errors.Is(err, pinagent.ErrExpired) || !got.Destroyed || got.DestroyReason != "expired" || got.Webhook.CallCount != 0 {
		t.Fatalf("expired consumption: %+v, %v", got, err)
	}
	if _, err := store.GetWebhook(ctx, pinOwner, direct.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("expired consumption did not commit removal: %v", err)
	}
	before, after := now.Add(-time.Second), now.Add(time.Second)
	older := createPinWebhook(t, store, agent, "older", &before, 0)
	edge := createPinWebhook(t, store, agent, "edge", &now, 0)
	future := createPinWebhook(t, store, agent, "future", &after, 0)
	unlimited := createPinWebhook(t, store, agent, "unlimited", nil, 0)
	for _, id := range []string{older.ID, edge.ID} {
		expired, err := store.SweepExpiredWebhooks(ctx, now, 1)
		if err != nil || len(expired) != 1 || expired[0].ID != id {
			t.Fatalf("sweep expected %s, got %+v, %v", id, expired, err)
		}
	}
	expired, err := store.SweepExpiredWebhooks(ctx, now, 10)
	if err != nil || len(expired) != 0 {
		t.Fatalf("unexpected additional expiry: %+v, %v", expired, err)
	}
	list, err := store.ListWebhooks(ctx, pinOwner, agent.ID)
	if err != nil || len(list) != 2 ||
		!slices.ContainsFunc(list, func(h pinagent.Webhook) bool { return h.ID == future.ID }) ||
		!slices.ContainsFunc(list, func(h pinagent.Webhook) bool { return h.ID == unlimited.ID }) {
		t.Fatalf("unexpired webhooks: %+v, %v", list, err)
	}
	if err := store.DeleteWebhook(ctx, pinOwner, future.ID); err != nil {
		t.Fatal(err)
	}
}

func TestPinAgentWebhookConcurrentCallLimit(t *testing.T) {
	dsn := dbtest.DSN(t)
	db, other := openPinStore(t, dsn), openPinStore(t, dsn)
	agent := createTestPin(t, db)
	const count, limit = 12, 4
	hook := createPinWebhook(t, db.PinAgents, agent, "concurrent", nil, limit)
	type attempt struct {
		result pinagent.WebhookConsumeResult
		err    error
	}
	start, calls := make(chan struct{}), make(chan attempt, count)
	stores := []*PinAgentStore{db.PinAgents, other.PinAgents}
	for i := range count {
		go func() {
			<-start
			result, err := stores[i%len(stores)].ConsumeWebhookCall(t.Context(), hook.TokenHash, time.Now().UTC())
			calls <- attempt{result: result, err: err}
		}()
	}
	close(start)
	var successful []int64
	destroyed := 0
	for range count {
		call := <-calls
		if errors.Is(call.err, pinagent.ErrNotFound) {
			continue
		}
		if call.err != nil {
			t.Errorf("consume call: %v", call.err)
			continue
		}
		successful = append(successful, call.result.Webhook.CallCount)
		if call.result.Destroyed {
			destroyed++
		}
	}
	slices.Sort(successful)
	if !slices.Equal(successful, []int64{1, 2, 3, 4}) || destroyed != 1 {
		t.Fatalf("call counts %v, destroy notifications %d", successful, destroyed)
	}
}

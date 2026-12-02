package sqlstore

import (
	"encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/pinagent"
)

func TestChatOpsChannelCRUD(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	agent := createTestPin(t, db)
	ctx := t.Context()
	store := db.PinAgents
	messageAt := time.Date(2026, 8, 24, 21, 0, 0, 987654321, time.FixedZone("local", 3600))
	draft := pinagent.ChatOpsChannel{
		ID: "channel", OwnerID: agent.OwnerID, PinAgentID: agent.ID, Name: "Operations",
		Provider: "telegram", TransportMode: "long_poll", TokenHash: "first-token",
		BotToken: "bot-secret", SigningSecret: "signing-secret", AppID: "app",
		AllowedUsers: []string{"user"}, AllowedChats: []string{"chat"}, AdminUsers: []string{"admin"},
		PermissionOverride: "WORKSPACE", Enabled: true, PollOffset: 123, LastError: "temporary error", LastMessageAt: &messageAt,
	}
	created := createChatOpsChannel(t, store, draft)
	assertRedactedJSON(t, created, "tokenHash", "botToken", "signingSecret")
	got, err := store.GetChatOpsChannelByTokenHash(ctx, draft.TokenHash)
	if err != nil {
		t.Fatal(err)
	}
	assertChatOpsChannel(t, got, created)
	got, err = store.GetChatOpsChannel(ctx, agent.OwnerID, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertChatOpsChannel(t, got, created)
	assertChatOpsOwnerScope(t, store, created)
	assertChatOpsUpdate(t, store, got)
	if err := store.DeleteChatOpsChannel(ctx, agent.OwnerID, draft.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetChatOpsChannelByTokenHash(ctx, draft.TokenHash); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("lookup after deletion: %v", err)
	}
}

func assertChatOpsChannel(t *testing.T, got, want pinagent.ChatOpsChannel) {
	t.Helper()
	if got.ID != want.ID || got.OwnerID != want.OwnerID || got.PinAgentID != want.PinAgentID ||
		got.Name != want.Name || got.Provider != want.Provider || got.TransportMode != want.TransportMode ||
		got.AppID != want.AppID || got.PermissionOverride != want.PermissionOverride {
		t.Error("stored channel configuration differs")
	}
	if !got.HasBotToken || !got.HasSigningSecret || got.BotToken != want.BotToken ||
		got.SigningSecret != want.SigningSecret || got.TokenHash != want.TokenHash {
		t.Error("stored channel credentials or presence flags differ")
	}
	if !slices.Equal(got.AllowedUsers, want.AllowedUsers) || !slices.Equal(got.AllowedChats, want.AllowedChats) ||
		!slices.Equal(got.AdminUsers, want.AdminUsers) {
		t.Error("stored channel access lists differ")
	}
	if !got.Enabled || got.PollOffset != want.PollOffset || got.LastError != want.LastError ||
		got.LastMessageAt == nil || !got.LastMessageAt.Equal(*want.LastMessageAt) {
		t.Error("stored channel state differs")
	}
	if got.CreatedAt.IsZero() || !got.CreatedAt.Equal(want.CreatedAt) || !got.UpdatedAt.Equal(want.UpdatedAt) {
		t.Error("stored channel timestamps differ")
	}
}

func assertChatOpsOwnerScope(t *testing.T, store *PinAgentStore, channel pinagent.ChatOpsChannel) {
	t.Helper()
	ctx := t.Context()
	if _, err := store.GetChatOpsChannel(ctx, otherPinOwner, channel.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("cross-owner get: %v", err)
	}
	if _, err := store.RotateChatOpsToken(ctx, otherPinOwner, channel.ID, "other-token"); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("cross-owner rotation: %v", err)
	}
	if err := store.DeleteChatOpsChannel(ctx, otherPinOwner, channel.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("cross-owner delete: %v", err)
	}
	channel.OwnerID = otherPinOwner
	if _, err := store.UpdateChatOpsChannel(ctx, channel); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("cross-owner update: %v", err)
	}
	channel.ID, channel.TokenHash = "mismatched-agent", "mismatched-hash"
	if _, err := store.CreateChatOpsChannel(ctx, channel); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("create with another owner's agent: %v", err)
	}
}

func assertChatOpsUpdate(t *testing.T, store *PinAgentStore, original pinagent.ChatOpsChannel) {
	t.Helper()
	draft := original
	draft.Name, draft.PinAgentID, draft.TokenHash = "Renamed channel", "different-agent", "different-token"
	draft.AllowedUsers, draft.AllowedChats, draft.AdminUsers = nil, []string{"new chat"}, nil
	draft.BotToken, draft.SigningSecret, draft.Enabled = "", "", false
	draft.PollOffset, draft.LastError, draft.LastMessageAt = 0, "", nil
	updated, err := store.UpdateChatOpsChannel(t.Context(), draft)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != draft.Name || updated.PinAgentID != original.PinAgentID || updated.TokenHash != original.TokenHash ||
		!updated.CreatedAt.Equal(original.CreatedAt) || updated.UpdatedAt.Before(original.UpdatedAt) {
		t.Error("update did not preserve the channel identity or persist its name")
	}
	if updated.AllowedUsers == nil || len(updated.AllowedUsers) != 0 || !slices.Equal(updated.AllowedChats, draft.AllowedChats) ||
		updated.AdminUsers == nil || len(updated.AdminUsers) != 0 {
		t.Error("update did not persist the channel access lists")
	}
	if updated.HasBotToken || updated.HasSigningSecret || updated.BotToken != "" || updated.SigningSecret != "" ||
		updated.Enabled || updated.PollOffset != 0 || updated.LastError != "" || updated.LastMessageAt != nil {
		t.Error("update did not clear the channel credentials and runtime state")
	}
}

func TestChatOpsChannelRotationAndLongPollListing(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	agent := createTestPin(t, db)
	store := db.PinAgents
	ctx := t.Context()
	createTargetTestPin(t, store, otherPinOwner, "other-agent")
	for _, row := range []struct {
		id, mode, ownerID, agentID string
		enabled                    bool
	}{
		{"disabled", "long_poll", agent.OwnerID, agent.ID, false},
		{"webhook", "webhook", agent.OwnerID, agent.ID, true},
		{"poll", "long_poll", agent.OwnerID, agent.ID, true},
		{"other", "long_poll", otherPinOwner, "other-agent", true},
	} {
		createChatOpsChannel(t, store, pinagent.ChatOpsChannel{
			ID: row.id, OwnerID: row.ownerID, PinAgentID: row.agentID, Name: row.id,
			TransportMode: row.mode, Enabled: row.enabled, TokenHash: row.id,
		})
	}
	list, err := store.ListChatOpsChannels(ctx, agent.OwnerID, agent.ID)
	if err != nil || len(list) != 3 {
		t.Fatalf("owner channel count = %d, %v", len(list), err)
	}
	list, err = store.ListChatOpsChannels(ctx, agent.OwnerID, "other-agent")
	if err != nil || len(list) != 0 {
		t.Fatalf("cross-owner channel count = %d, %v", len(list), err)
	}
	list, err = store.ListEnabledLongPollChatOps(ctx)
	if err != nil || len(list) != 2 || list[0].ID != "other" || list[1].ID != "poll" {
		t.Fatalf("enabled long-poll channel count or IDs differ: %d, %v", len(list), err)
	}
	assertChatOpsRotation(t, store, agent)
}

func assertChatOpsRotation(t *testing.T, store *PinAgentStore, agent pinagent.Agent) {
	t.Helper()
	ctx := t.Context()
	duplicate := pinagent.ChatOpsChannel{
		ID: "duplicate", OwnerID: agent.OwnerID, PinAgentID: agent.ID, Name: "Duplicate token", TokenHash: "other",
	}
	if _, err := store.CreateChatOpsChannel(ctx, duplicate); !errors.Is(err, pinagent.ErrConflict) {
		t.Errorf("creating with a duplicate token: %v", err)
	}
	if _, err := store.RotateChatOpsToken(ctx, agent.OwnerID, "poll", "other"); !errors.Is(err, pinagent.ErrConflict) {
		t.Errorf("rotating to a duplicate token: %v", err)
	}
	if got, err := store.GetChatOpsChannelByTokenHash(ctx, "poll"); err != nil || got.ID != "poll" {
		t.Fatalf("old token after failed rotation: %v", err)
	}
	rotated, err := store.RotateChatOpsToken(ctx, agent.OwnerID, "poll", "rotated")
	if err != nil || rotated.TokenHash != "rotated" {
		t.Fatalf("rotation failed: %v", err)
	}
	if got, err := store.GetChatOpsChannelByTokenHash(ctx, "rotated"); err != nil || got.ID != rotated.ID {
		t.Errorf("rotated token lookup: %v", err)
	}
	if _, err := store.GetChatOpsChannelByTokenHash(ctx, "poll"); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("old token after rotation: %v", err)
	}
}

func TestWebPushSubscriptionLifecycle(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	seedAccounts(t, db, pinOwner, otherPinOwner)
	store := db.PinAgents
	ctx := t.Context()
	endpoint := "https://push.example.test/" + strings.Repeat("token", 1024)
	draft := pinagent.WebPushSubscription{
		ID: "subscription", OwnerID: pinOwner, Endpoint: endpoint, P256DH: "public-key", Auth: "auth-secret", UserAgent: "browser",
	}
	created := upsertWebPush(t, store, draft)
	assertRedactedJSON(t, created, "p256dh", "auth")
	if created.ID != draft.ID || created.CreatedAt.IsZero() || created.LastUsedAt != nil {
		t.Fatal("subscription creation did not set its ID and timestamps")
	}
	usedAt := time.Date(2026, 8, 24, 21, 0, 0, 987654321, time.FixedZone("local", 3600))
	if err := store.TouchWebPushSubscription(ctx, otherPinOwner, created.ID, usedAt); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("cross-owner touch: %v", err)
	}
	if err := store.TouchWebPushSubscription(ctx, pinOwner, created.ID, usedAt); err != nil {
		t.Fatal(err)
	}
	draft.ID, draft.P256DH, draft.Auth, draft.UserAgent = "registration", "new-key", "new-auth", "new-browser"
	refreshed := upsertWebPush(t, store, draft)
	if refreshed.ID != created.ID || !refreshed.CreatedAt.Equal(created.CreatedAt) ||
		refreshed.LastUsedAt == nil || !refreshed.LastUsedAt.Equal(store.automationTime(usedAt)) {
		t.Fatal("refresh did not preserve the subscription ID and usage history")
	}
	records, err := store.ListWebPushSubscriptions(ctx, pinOwner)
	if err != nil || len(records) != 1 {
		t.Fatalf("subscription count = %d, %v", len(records), err)
	}
	if records[0].Endpoint != draft.Endpoint || records[0].P256DH != draft.P256DH ||
		records[0].Auth != draft.Auth || records[0].UserAgent != draft.UserAgent {
		t.Error("list did not return the full endpoint and refreshed subscription values")
	}
	assertWebPushDeleteScope(t, store, created)
}

func assertWebPushDeleteScope(t *testing.T, store *PinAgentStore, sub pinagent.WebPushSubscription) {
	t.Helper()
	ctx := t.Context()
	if err := store.DeleteWebPushSubscription(ctx, otherPinOwner, sub.Endpoint); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("cross-owner endpoint delete: %v", err)
	}
	if err := store.DeleteWebPushSubscriptionByID(ctx, otherPinOwner, sub.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("cross-owner ID delete: %v", err)
	}
	other := sub
	other.ID, other.OwnerID = "other-subscription", otherPinOwner
	upsertWebPush(t, store, other)
	if err := store.DeleteWebPushSubscription(ctx, pinOwner, sub.Endpoint); err != nil {
		t.Fatal(err)
	}
	list, err := store.ListWebPushSubscriptions(ctx, otherPinOwner)
	if err != nil || len(list) != 1 || list[0].ID != other.ID {
		t.Fatalf("owner's subscription disappeared after another owner deleted the same endpoint: %v", err)
	}
	if err := store.DeleteWebPushSubscriptionByID(ctx, otherPinOwner, other.ID); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{pinOwner, otherPinOwner} {
		list, err := store.ListWebPushSubscriptions(ctx, owner)
		if err != nil || len(list) != 0 {
			t.Errorf("subscription count for %s after delete = %d, %v", owner, len(list), err)
		}
	}
}

func TestWebPushSubscriptionConcurrentUpsertAndIDConflict(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	seedAccounts(t, db, pinOwner, otherPinOwner)
	store := db.PinAgents
	ctx := t.Context()
	const endpoint = "https://push.example.test/shared"
	var ids [2]string
	var workers sync.WaitGroup
	for i, id := range []string{"first-id", "second-id"} {
		workers.Go(func() {
			got, err := store.UpsertWebPushSubscription(ctx, pinagent.WebPushSubscription{
				ID: id, OwnerID: pinOwner, Endpoint: endpoint, Auth: "original",
			})
			if err != nil {
				t.Errorf("concurrent subscription upsert: %v", err)
			}
			ids[i] = got.ID
		})
	}
	workers.Wait()
	if ids[0] == "" || ids[0] != ids[1] {
		t.Fatalf("upserts returned different subscription IDs: %v", ids)
	}
	conflict := pinagent.WebPushSubscription{ID: ids[0], OwnerID: otherPinOwner, Endpoint: endpoint, Auth: "different"}
	if _, err := store.UpsertWebPushSubscription(ctx, conflict); !errors.Is(err, pinagent.ErrConflict) {
		t.Errorf("upsert with another owner's ID: %v", err)
	}
	got, err := store.ListWebPushSubscriptions(ctx, pinOwner)
	if err != nil || len(got) != 1 || got[0].Auth != "original" {
		t.Errorf("colliding ID altered the existing subscription: %v", err)
	}
}

func TestChatOpsVersion12Migration(t *testing.T) {
	dsn := dbtest.EmptyDSN(t)
	var agent pinagent.Agent
	preparePinAgentMigration(t, dsn, 11, schema.ChatOpsTables, func(old *Database) {
		agent = createTestPin(t, old)
	})
	migrated := openPinStore(t, dsn)
	assertStepRuntimeVersion(t, migrated.db)
	assertMigratedPinAgentTables(t, migrated.db, schema.ChatOpsTables)
	store := migrated.PinAgents
	ctx := t.Context()
	channel := createChatOpsChannel(t, store, pinagent.ChatOpsChannel{
		ID: "channel", OwnerID: agent.OwnerID, PinAgentID: agent.ID, Name: "Migrated channel", TokenHash: "token",
	})
	upsertWebPush(t, store, pinagent.WebPushSubscription{
		ID: "subscription", OwnerID: agent.OwnerID, Endpoint: "https://push.example.test/migrated",
	})
	if err := store.DeletePinAgent(ctx, agent.OwnerID, agent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetChatOpsChannel(ctx, agent.OwnerID, channel.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("channel did not cascade with its agent: %v", err)
	}
	if err := migrated.db.WithContext(ctx).Exec("DELETE FROM users WHERE id = ?", agent.OwnerID).Error; err != nil {
		t.Fatal(err)
	}
	list, err := store.ListWebPushSubscriptions(ctx, agent.OwnerID)
	if err != nil || len(list) != 0 {
		t.Errorf("subscription count after owner deletion = %d, %v", len(list), err)
	}
}

func createChatOpsChannel(t *testing.T, store *PinAgentStore, ch pinagent.ChatOpsChannel) pinagent.ChatOpsChannel {
	t.Helper()
	created, err := store.CreateChatOpsChannel(t.Context(), ch)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func upsertWebPush(t *testing.T, store *PinAgentStore, sub pinagent.WebPushSubscription) pinagent.WebPushSubscription {
	t.Helper()
	saved, err := store.UpsertWebPushSubscription(t.Context(), sub)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func assertRedactedJSON(t *testing.T, value any, fields ...string) {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, field := range fields {
		if _, ok := decoded[field]; ok {
			t.Errorf("JSON exposed %q", field)
		}
	}
}

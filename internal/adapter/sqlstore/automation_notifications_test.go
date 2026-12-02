package sqlstore

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/pinagent"
)

func TestNotificationChannels(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	seedAccounts(t, db, pinOwner, otherPinOwner)
	store := db.PinAgents
	ctx := t.Context()
	channel := pinagent.NotificationChannel{
		ID: "channel", OwnerID: pinOwner, Name: "team", Kind: "slack",
		Endpoint: "https://example.test", Secret: "token", Target: "team-alerts", Enabled: true,
	}
	created, err := store.CreateNotificationChannel(ctx, channel)
	if err != nil || !created.HasSecret || created.Secret != channel.Secret {
		t.Fatalf("created channel = %+v, %v", created, err)
	}
	byName, err := store.GetNotificationChannelByName(ctx, channel.OwnerID, channel.Name)
	if err != nil || byName.ID != channel.ID || !byName.HasSecret || byName.Target != channel.Target {
		t.Fatalf("channel by name = %+v, %v", byName, err)
	}
	if _, err := store.GetNotificationChannel(ctx, otherPinOwner, channel.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-owner channel read = %v", err)
	}
	if _, err := store.GetNotificationChannelByName(ctx, otherPinOwner, channel.Name); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-owner channel lookup = %v", err)
	}
	duplicate := channel
	duplicate.ID = "duplicate"
	if _, err := store.CreateNotificationChannel(ctx, duplicate); !errors.Is(err, pinagent.ErrConflict) {
		t.Fatalf("same-owner duplicate name = %v", err)
	}
	duplicate.OwnerID = otherPinOwner
	if _, err := store.CreateNotificationChannel(ctx, duplicate); err != nil {
		t.Fatal(err)
	}
	channel.Secret, channel.Enabled, channel.LastError = "", false, "delivery failed"
	channel.LastSentAt = new(time.Now().UTC().Truncate(time.Microsecond))
	updated, err := store.UpdateNotificationChannel(ctx, channel)
	if err != nil || updated.HasSecret || updated.Enabled || updated.LastError != channel.LastError ||
		updated.LastSentAt == nil || !updated.LastSentAt.Equal(*channel.LastSentAt) {
		t.Fatalf("updated channel = %+v, %v", updated, err)
	}
	listed, err := store.ListNotificationChannels(ctx, pinOwner)
	if err != nil || len(listed) != 1 || listed[0].ID != channel.ID || listed[0].HasSecret {
		t.Fatalf("listed channels = %+v, %v", listed, err)
	}
	if err := store.DeleteNotificationChannel(ctx, otherPinOwner, channel.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-owner channel deletion = %v", err)
	}
	if err := store.DeleteNotificationChannel(ctx, pinOwner, channel.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetNotificationChannel(ctx, pinOwner, channel.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("channel after deletion = %v", err)
	}
}

func TestNotificationsReadLifecycle(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	seedAccounts(t, db, pinOwner, otherPinOwner)
	store := db.PinAgents
	ctx := t.Context()
	notice := pinagent.Notification{
		OwnerID: pinOwner, Severity: "warn", Title: "Attention", Body: "Details", Source: "system",
		Channels: []string{"team", "personal"}, DeliveryStatus: "pending", Silenced: true,
	}
	for id, ownerID := range map[string]string{"first": pinOwner, "second": pinOwner, "other": otherPinOwner} {
		notice.ID, notice.OwnerID = id, ownerID
		if _, err := store.CreateNotification(ctx, notice); err != nil {
			t.Fatal(err)
		}
	}
	limited, err := store.ListNotifications(ctx, pinOwner, false, 1)
	if err != nil || len(limited) != 1 || limited[0].OwnerID != pinOwner ||
		!slices.Equal(limited[0].Channels, notice.Channels) || !limited[0].Silenced || limited[0].SessionID != "" {
		t.Fatalf("limited notifications = %+v, %v", limited, err)
	}
	readAt := time.Now().UTC().Truncate(time.Microsecond)
	if err := store.MarkNotificationRead(ctx, otherPinOwner, "first", readAt); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-owner mark read = %v", err)
	}
	if count, err := store.CountUnreadNotifications(ctx, pinOwner); err != nil || count != 2 {
		t.Fatalf("initial unread count = %d, %v", count, err)
	}
	if err := store.MarkNotificationRead(ctx, pinOwner, "first", readAt); err != nil {
		t.Fatal(err)
	}
	later := readAt.Add(time.Minute)
	if err := store.MarkNotificationRead(ctx, pinOwner, "first", later); err != nil {
		t.Fatal(err)
	}
	unread, err := store.ListNotifications(ctx, pinOwner, true, 0)
	if err != nil || len(unread) != 1 || unread[0].ID != "second" {
		t.Fatalf("unread notifications = %+v, %v", unread, err)
	}
	if err := store.MarkAllNotificationsRead(ctx, pinOwner, later); err != nil {
		t.Fatal(err)
	}
	if count, err := store.CountUnreadNotifications(ctx, pinOwner); err != nil || count != 0 {
		t.Fatalf("final unread count = %d, %v", count, err)
	}
	if count, err := store.CountUnreadNotifications(ctx, otherPinOwner); err != nil || count != 1 {
		t.Fatalf("other owner's unread count = %d, %v", count, err)
	}
	all, err := store.ListNotifications(ctx, pinOwner, false, 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("read notifications = %+v, %v", all, err)
	}
	for _, item := range all {
		want := map[string]time.Time{"first": readAt, "second": later}[item.ID]
		if item.ReadAt == nil || !item.ReadAt.Equal(want) {
			t.Errorf("%s read at %v, want %v", item.ID, item.ReadAt, want)
		}
	}
	if err := store.DeleteNotification(ctx, otherPinOwner, "first"); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-owner notification deletion = %v", err)
	}
	if err := store.DeleteNotification(ctx, pinOwner, "first"); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkNotificationRead(ctx, pinOwner, "first", later); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("mark read after deletion = %v", err)
	}
}

func TestNotificationPreferencesUpsert(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	seedAccounts(t, db, pinOwner, otherPinOwner)
	store := db.PinAgents
	ctx := t.Context()
	if _, err := store.GetNotificationPreferences(ctx, pinOwner); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("missing preferences = %v", err)
	}
	prefs := pinagent.NotificationPreferences{
		OwnerID: pinOwner, QuietHoursEnabled: true, QuietStart: "22:00", QuietEnd: "07:00",
		Timezone: "Europe/London", MinExternalSeverity: "warn",
	}
	saved, err := store.SaveNotificationPreferences(ctx, prefs)
	if err != nil || !saved.QuietHoursEnabled || saved.UpdatedAt.IsZero() {
		t.Fatalf("saved preferences = %+v, %v", saved, err)
	}
	prefs.QuietHoursEnabled, prefs.QuietStart, prefs.MinExternalSeverity = false, "", "urgent"
	saved, err = store.SaveNotificationPreferences(ctx, prefs)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := store.GetNotificationPreferences(ctx, pinOwner)
	if err != nil || stored.QuietHoursEnabled || stored.QuietStart != "" || stored.QuietEnd != "07:00" ||
		stored.MinExternalSeverity != "urgent" || stored.Timezone != prefs.Timezone || !stored.UpdatedAt.Equal(saved.UpdatedAt) {
		t.Fatalf("stored preferences = %+v, %v", stored, err)
	}
	if _, err := store.GetNotificationPreferences(ctx, otherPinOwner); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("other owner's preferences = %v", err)
	}
}

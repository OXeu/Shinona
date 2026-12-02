package notify

import (
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/pinagent"
)

const testOwner = "alice"
const otherOwner = "bob"

func testService(t *testing.T) (*Service, *sqlstore.PinAgentStore) {
	t.Helper()
	db, err := sqlstore.Open(t.Context(), dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, owner := range []string{testOwner, otherOwner} {
		identity := auth.Identity{Issuer: "https://fixture.example.test", Subject: owner, Email: owner + "@example.test"}
		if _, err := db.Accounts.OAuthUser(t.Context(), identity, owner); err != nil {
			t.Fatal(err)
		}
	}
	store := db.PinAgents
	return &Service{Channels: store, Notifications: store, Agents: store}, store
}

func createTestChannel(t *testing.T, s *Service, name, endpoint string, enabled bool) pinagent.NotificationChannel {
	t.Helper()
	ch, err := s.CreateChannel(t.Context(), testOwner, CreateChannelInput{
		Name: name, Kind: kindWebhook, Endpoint: endpoint, Enabled: enabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func TestChannelValidationAndOwnership(t *testing.T) {
	s, _ := testService(t)
	ctx := t.Context()
	name := strings.Repeat("界", 80)
	input := CreateChannelInput{Name: " " + name + " ", Kind: kindSlack, Endpoint: "https://example.test/hooks"}
	ch, err := s.CreateChannel(ctx, testOwner, input)
	if err != nil || ch.Name != name || ch.OwnerID != testOwner {
		t.Fatalf("channel name = %q, owner = %q, error = %v", ch.Name, ch.OwnerID, err)
	}
	if _, err := s.CreateChannel(ctx, testOwner, input); !errors.Is(err, pinagent.ErrConflict) {
		t.Fatalf("duplicate channel error = %v", err)
	}
	if _, err := s.CreateChannel(ctx, otherOwner, input); err != nil {
		t.Fatalf("same name in another account: %v", err)
	}
	for _, invalidName := range []string{"", " ", name + "界", string([]byte{0xff})} {
		input.Name = invalidName
		if _, err := s.CreateChannel(ctx, testOwner, input); !errors.Is(err, pinagent.ErrInvalid) {
			t.Errorf("name %q validation = %v", invalidName, err)
		}
	}

	if _, err := s.GetChannel(ctx, otherOwner, ch.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("cross-owner get error = %v", err)
	}
	if err := s.DeleteChannel(ctx, otherOwner, ch.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("cross-owner delete error = %v", err)
	}
	if err := s.DeleteChannel(ctx, testOwner, ch.ID); err != nil {
		t.Fatal(err)
	}
	listed, err := s.ListChannels(ctx, testOwner)
	if err != nil || len(listed) != 0 {
		t.Fatalf("channels after deletion = %v, %v", listed, err)
	}
}

func TestChannelSecretPreservation(t *testing.T) {
	s, store := testService(t)
	ctx := t.Context()
	const original = "original-secret"
	ch, err := s.CreateChannel(ctx, testOwner, CreateChannelInput{
		Name: "test", Kind: kindWebhook, Endpoint: "https://EXAMPLE.test:443/", Secret: original,
	})
	if err != nil || ch.Endpoint != "https://example.test" {
		t.Fatalf("canonical endpoint = %q, error = %v", ch.Endpoint, err)
	}
	assertRedactedChannel(t, ch, original)

	sameEndpoint := " https://Example.Test/ "
	ch, err = s.UpdateChannel(ctx, testOwner, ch.ID, UpdateChannelInput{Endpoint: &sameEndpoint, Name: new("renamed")})
	if err != nil || ch.Name != "renamed" {
		t.Fatalf("canonical endpoint update: %v", err)
	}
	assertRedactedChannel(t, ch, original)
	stored, err := store.GetNotificationChannel(ctx, testOwner, ch.ID)
	if err != nil || stored.Secret != original {
		t.Fatal("omitted secret was not preserved")
	}

	newEndpoint := "https://example.test/new"
	for _, secret := range []*string{nil, new(""), new(original)} {
		_, err := s.UpdateChannel(ctx, testOwner, ch.ID, UpdateChannelInput{Endpoint: &newEndpoint, Secret: secret})
		if !errors.Is(err, pinagent.ErrInvalid) {
			t.Fatalf("endpoint change without fresh secret = %v", err)
		}
	}
	stored, err = store.GetNotificationChannel(ctx, testOwner, ch.ID)
	if err != nil || stored.Secret != original || stored.Endpoint != ch.Endpoint {
		t.Fatal("rejected update modified the channel")
	}
	ch, err = s.UpdateChannel(ctx, testOwner, ch.ID, UpdateChannelInput{Endpoint: &newEndpoint, Secret: new("replacement")})
	if err != nil || ch.Endpoint != newEndpoint {
		t.Fatalf("secret replacement failed: %v", err)
	}
	assertRedactedChannel(t, ch, "replacement")
	ch, err = s.UpdateChannel(ctx, testOwner, ch.ID, UpdateChannelInput{Secret: new("")})
	if err != nil || ch.HasSecret {
		t.Fatalf("optional secret clearing failed: %v", err)
	}
}

func assertRedactedChannel(t *testing.T, ch pinagent.NotificationChannel, secret string) {
	t.Helper()
	raw, err := json.Marshal(ch)
	if err != nil || ch.Secret != "" || !ch.HasSecret || strings.Contains(string(raw), secret) {
		t.Fatal("channel response failed to redact the secret")
	}
}

func TestTelegramChannelValidation(t *testing.T) {
	s, _ := testService(t)
	ctx := t.Context()
	input := CreateChannelInput{Name: "Telegram", Kind: kindTelegram, Target: "-100123", Secret: "123:abc"}
	ch, err := s.CreateChannel(ctx, testOwner, input)
	if err != nil || ch.Endpoint != telegramEndpoint || ch.Target != input.Target {
		t.Fatalf("Telegram endpoint = %q, target = %q, error = %v", ch.Endpoint, ch.Target, err)
	}
	for _, patch := range []UpdateChannelInput{{Secret: new("")}, {Secret: new("bot/path")}, {Target: new(" ")}} {
		if _, err := s.UpdateChannel(ctx, testOwner, ch.ID, patch); !errors.Is(err, pinagent.ErrInvalid) {
			t.Errorf("invalid Telegram update error = %v", err)
		}
	}
}

func TestNotificationCenterLifecycle(t *testing.T) {
	s, _ := testService(t)
	ctx := t.Context()
	now := time.Date(2026, 6, 1, 15, 30, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	first, err := s.Dispatch(ctx, testOwner, DispatchInput{Title: "First"})
	if err != nil || first.DeliveryStatus != statusInAppOnly || first.Severity != severityInfo || first.Source != "system" {
		t.Fatalf("first entry = %+v, %v", first, err)
	}
	second, err := s.Dispatch(ctx, testOwner, DispatchInput{Title: "Second", Silenced: true, External: true})
	if err != nil || !second.Silenced || second.DeliveryStatus != statusSilenced {
		t.Fatalf("silenced entry = %+v, %v", second, err)
	}
	if unread, err := s.CountUnread(ctx, testOwner); err != nil || unread != 2 {
		t.Fatalf("initial unread count = %d, %v", unread, err)
	}
	if err := s.MarkRead(ctx, otherOwner, first.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-owner mark read error = %v", err)
	}
	if err := s.MarkRead(ctx, testOwner, first.ID); err != nil {
		t.Fatal(err)
	}
	unread, err := s.ListNotifications(ctx, testOwner, true, 1)
	if err != nil || len(unread) != 1 || unread[0].ID != second.ID {
		t.Fatalf("unread entries = %+v, %v", unread, err)
	}
	if err := s.MarkAllRead(ctx, testOwner); err != nil {
		t.Fatal(err)
	}
	if unread, err := s.CountUnread(ctx, testOwner); err != nil || unread != 0 {
		t.Fatalf("final unread count = %d, %v", unread, err)
	}
	if err := s.DeleteNotification(ctx, testOwner, second.ID); err != nil {
		t.Fatal(err)
	}
	listed, err := s.ListNotifications(ctx, testOwner, false, 1)
	if err != nil || len(listed) != 1 || listed[0].ID != first.ID || listed[0].ReadAt == nil || !listed[0].ReadAt.Equal(now) {
		t.Fatalf("remaining entry = %+v, %v", listed, err)
	}
}

func TestDispatchChannelSelectionAndFailures(t *testing.T) {
	s, _ := testService(t)
	s.AllowPrivateEndpoints = true
	var received atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		if r.URL.Path == "/failure" {
			http.Error(w, "provider response must stay private", http.StatusBadGateway)
		}
	}))
	defer server.Close()
	primary := createTestChannel(t, s, "primary", server.URL, true)
	failure := createTestChannel(t, s, "failure", server.URL+"/failure", true)
	createTestChannel(t, s, "disabled", server.URL, false)

	ctx := t.Context()
	input := DispatchInput{Title: "Report", External: true}
	n, err := s.Dispatch(ctx, testOwner, input)
	if err != nil || n.DeliveryStatus != statusPartialFailure || !slices.Equal(n.Channels, []string{"failure", "primary"}) {
		t.Fatalf("dispatch to enabled channels = %+v, %v", n, err)
	}
	if received.Load() != 2 {
		t.Fatalf("received %d requests, want 2", received.Load())
	}
	ch, err := s.GetChannel(ctx, testOwner, primary.ID)
	if err != nil || ch.LastSentAt == nil || ch.LastError != "" {
		t.Fatalf("success channel state = %+v, %v", ch, err)
	}
	ch, err = s.GetChannel(ctx, testOwner, failure.ID)
	if err != nil || ch.LastSentAt != nil || ch.LastError != "notification endpoint returned HTTP 502" {
		t.Fatalf("failed channel state = %+v, %v", ch, err)
	}

	input.ChannelNames = []string{primary.ID, primary.Name}
	n, err = s.Dispatch(ctx, testOwner, input)
	if err != nil || n.DeliveryStatus != statusSent || !slices.Equal(n.Channels, []string{primary.Name}) || received.Load() != 3 {
		t.Fatalf("deduplicated dispatch = %+v, requests = %d, error = %v", n, received.Load(), err)
	}

	input.ChannelNames = []string{primary.Name, "disabled"}
	n, err = s.Dispatch(ctx, testOwner, input)
	if !errors.Is(err, pinagent.ErrDisabled) || n.ID == "" || n.DeliveryStatus != statusFailed || received.Load() != 3 {
		t.Fatalf("dispatch with a disabled channel = %+v, requests = %d, error = %v", n, received.Load(), err)
	}
}

func TestOldDeliveryLeavesUpdatedChannelIntact(t *testing.T) {
	s, _ := testService(t)
	s.AllowPrivateEndpoints = true
	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	ch := createTestChannel(t, s, "changing", server.URL, true)
	done := make(chan error, 1)
	ctx := t.Context()
	go func() {
		_, err := s.TestChannel(ctx, testOwner, ch.ID)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("delivery did not start")
	}
	endpoint := server.URL + "/replacement"
	updated, err := s.UpdateChannel(ctx, testOwner, ch.ID, UpdateChannelInput{Endpoint: &endpoint, Secret: new("replacement")})
	close(release)
	if err != nil || updated.Endpoint != endpoint {
		t.Fatalf("channel update = %+v, %v", updated, err)
	}
	if err := <-done; err != nil {
		t.Fatalf("old delivery failed: %v", err)
	}
	current, err := s.GetChannel(ctx, testOwner, ch.ID)
	if err != nil || current.Endpoint != endpoint || !current.HasSecret || current.LastSentAt != nil || current.LastError != "" {
		t.Fatalf("old delivery changed current channel state: %+v, %v", current, err)
	}
}

func TestNotifyScheduleOutcome(t *testing.T) {
	s, store := testService(t)
	ctx := t.Context()
	agent, err := store.CreatePinAgent(ctx, pinagent.Agent{ID: "agent", OwnerID: testOwner, SessionID: "session", Name: "Automation"})
	if err != nil {
		t.Fatal(err)
	}
	schedule, err := store.CreateSchedule(ctx, pinagent.Schedule{
		ID: "schedule", OwnerID: testOwner, PinAgentID: agent.ID, Name: "Inspection", Prompt: "Inspect", Kind: "once",
	})
	if err != nil {
		t.Fatal(err)
	}
	run, err := store.CreateScheduleRun(ctx, pinagent.ScheduleRun{
		ID: "schedule-run", OwnerID: testOwner, PinAgentID: agent.ID, ScheduleID: schedule.ID, SessionID: agent.SessionID,
		Status: "failed", Summary: "Check failed", ErrorText: "No response",
	})
	if err != nil {
		t.Fatal(err)
	}

	input := ScheduleOutcomeInput{
		OwnerID: testOwner, PinAgentID: agent.ID, ScheduleID: schedule.ID, ScheduleName: schedule.Name,
		ScheduleRunID: run.ID, SessionID: agent.SessionID, Summary: run.Summary, ErrorText: run.ErrorText,
	}
	for _, tc := range []struct {
		mode, status string
		want         int64
	}{
		{"silent", "failed", 0}, {"agent", "failed", 0}, {"on_error", "succeeded", 0},
		{"always", "silenced", 0}, {"always", "skipped", 0}, {"always", "succeeded", 1}, {"on_error", "failed", 2},
	} {
		input.NotifyMode, input.Status = tc.mode, tc.status
		if err := s.NotifyScheduleOutcome(ctx, input); err != nil {
			t.Fatalf("%s/%s: %v", tc.mode, tc.status, err)
		}
		if count, err := s.CountUnread(ctx, testOwner); err != nil || count != tc.want {
			t.Fatalf("%s/%s yielded %d unread, want %d, error = %v", tc.mode, tc.status, count, tc.want, err)
		}
	}
	entries, err := s.ListNotifications(ctx, testOwner, true, 2)
	if err != nil || len(entries) != 2 {
		t.Fatalf("schedule entries = %+v, %v", entries, err)
	}
	for _, entry := range entries {
		if entry.ScheduleRunID != run.ID || entry.ScheduleID != schedule.ID || entry.SessionID != agent.SessionID ||
			entry.PinAgentID != agent.ID || entry.Source != "schedule" {
			t.Errorf("incorrect schedule metadata: %+v", entry)
		}
	}
	if !slices.ContainsFunc(entries, func(entry pinagent.Notification) bool {
		return entry.Severity == severityWarn && strings.Contains(entry.Body, run.ErrorText)
	}) {
		t.Error("failed schedule outcome lacks a warning with the error")
	}
}

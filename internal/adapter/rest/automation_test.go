package rest

import (
	"encoding/json/v2"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/OXeu/shinona/internal/adapter/chatops"
	"github.com/OXeu/shinona/internal/adapter/notify"
	"github.com/OXeu/shinona/internal/adapter/schedule"
	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

func addAutomationRESTServices(
	t *testing.T, pins *PinAgentServices, store *sqlstore.PinAgentStore, runs *run.Service, logger *slog.Logger,
) {
	t.Helper()
	pins.Schedules = &schedule.Service{Agents: store, Schedules: store, Runs: store, Runner: runs, Lifetime: t.Context(), Logger: logger}
	pins.Notifications = &notify.Service{
		Agents: store, Channels: store, Notifications: store, WebPush: store, AllowPrivateEndpoints: true,
	}
	pins.ChatOps = &chatops.Service{
		Agents: store, Channels: store, Runner: runs, Origin: func() string { return pinWebhookOrigin }, Lifetime: t.Context(), Logger: logger,
	}
	t.Cleanup(pins.Schedules.Wait)
}

func TestScheduleRESTLifecycle(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	agent := f.create(t, map[string]any{"name": "On call", "enabledPlugins": []string{"schedule"}}).PinAgent
	path := "/pin-agents/" + agent.ID + "/schedules"
	checkCode(t, f.request(t, "", http.MethodGet, path, nil, http.StatusUnauthorized), "AUTH_REQUIRED")
	checkCode(t, f.request(t, "bob", http.MethodGet, path, nil, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	empty := decode[schedulesResponse](t, f.request(t, "alice", http.MethodGet, path, nil, http.StatusOK))
	if empty.Schedules == nil || len(empty.Schedules) != 0 {
		t.Fatalf("empty schedules = %+v", empty)
	}
	draft := map[string]any{
		"name": "Daily status", "prompt": "Check the queue", "kind": "cron", "cronExpr": "0 9 * * *",
		"timezone": "Europe/Paris", "sessionMode": "main", "overlapPolicy": "queue",
		"timeoutSeconds": 172800, "maxRuns": 3, "notifyMode": "always", "notifyChannels": []string{"ops"},
	}
	checkCode(t, f.request(t, "alice", http.MethodPost, path, draft, http.StatusForbidden,
		"Sec-Fetch-Site", "cross-site"), "CROSS_ORIGIN_REQUEST")
	checkCode(t, f.request(t, "bob", http.MethodPost, path, draft, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	item := decode[scheduleResponse](t, f.request(t, "alice", http.MethodPost, path, draft, http.StatusCreated)).Schedule
	if item.ID == "" || item.PinAgentID != agent.ID || !item.Enabled || item.NextRunAt == nil ||
		item.Name != "Daily status" || item.Prompt != "Check the queue" || item.Kind != "cron" || item.CronExpr != "0 9 * * *" ||
		item.Timezone != "Europe/Paris" || item.SessionMode != "main" || item.OverlapPolicy != "queue" ||
		item.TimeoutSeconds != 172800 || item.MaxRuns != 3 || item.NotifyMode != "always" ||
		!slices.Equal(item.NotifyChannels, []string{"ops"}) {
		t.Fatalf("created schedule = %+v", item)
	}
	itemPath := path + "/" + item.ID
	patched := decode[scheduleResponse](t, f.request(t, "alice", http.MethodPatch, itemPath, map[string]any{
		"name": "Follow-up", "kind": "once", "delaySeconds": 3600, "maxRuns": 0, "notifyChannels": []string{},
	}, http.StatusOK)).Schedule
	if patched.Name != "Follow-up" || patched.Kind != "once" || patched.RunAt == nil || patched.MaxRuns != 0 ||
		patched.Prompt != item.Prompt || patched.TimeoutSeconds != item.TimeoutSeconds ||
		patched.NotifyChannels == nil || len(patched.NotifyChannels) != 0 {
		t.Fatalf("patched schedule = %+v", patched)
	}
	list := decode[schedulesResponse](t, f.request(t, "alice", http.MethodGet, path, nil, http.StatusOK))
	if len(list.Schedules) != 1 || list.Schedules[0].ID != item.ID {
		t.Fatalf("listed schedules = %+v", list)
	}
	testScheduleRESTIsolation(t, f, itemPath)
	testScheduleRESTRun(t, f, itemPath, item)
	f.request(t, "alice", http.MethodDelete, itemPath, nil, http.StatusNoContent)
	checkCode(t, f.request(t, "alice", http.MethodGet, itemPath+"/runs", nil, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
}

func testScheduleRESTIsolation(t *testing.T, f pinAgentRESTFixture, itemPath string) {
	t.Helper()
	for _, row := range []struct {
		method, suffix string
		body           any
	}{
		{http.MethodPatch, "", map[string]string{"name": "Hijacked"}},
		{http.MethodPost, "/toggle", map[string]bool{"enabled": false}},
		{http.MethodPost, "/run", nil},
		{http.MethodGet, "/runs", nil},
		{http.MethodDelete, "", nil},
	} {
		checkCode(t, f.request(t, "bob", row.method, itemPath+row.suffix, row.body, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	}
}

func testScheduleRESTRun(t *testing.T, f pinAgentRESTFixture, path string, item pinagent.Schedule) {
	t.Helper()
	runsPath := path + "/runs?limit=50"
	empty := decode[scheduleRunsResponse](t, f.request(t, "alice", http.MethodGet, runsPath, nil, http.StatusOK))
	if empty.Runs == nil || len(empty.Runs) != 0 {
		t.Fatalf("empty runs = %+v", empty)
	}
	checkCode(t, f.request(t, "alice", http.MethodPost, path+"/toggle", nil, http.StatusUnsupportedMediaType), "JSON_REQUIRED")
	checkCode(t, f.request(t, "alice", http.MethodPost, path+"/toggle", map[string]bool{}, http.StatusBadRequest), "PIN_AGENT_INVALID")
	for _, enabled := range []bool{false, true, false} {
		result := decode[scheduleResponse](t, f.request(t, "alice", http.MethodPost, path+"/toggle",
			map[string]bool{"enabled": enabled}, http.StatusOK))
		if result.Schedule.Enabled != enabled || (result.Schedule.NextRunAt != nil) != enabled {
			t.Fatalf("toggled schedule = %+v", result.Schedule)
		}
	}
	checkCode(t, f.request(t, "alice", http.MethodPost, path+"/run", nil, http.StatusForbidden,
		"Sec-Fetch-Site", "cross-site"), "CROSS_ORIGIN_REQUEST")
	run := decode[scheduleRunResponse](t, f.request(t, "alice", http.MethodPost, path+"/run", nil, http.StatusAccepted)).Run
	if run.ID == "" || run.RunID == "" || run.ScheduleID != item.ID || run.PinAgentID != item.PinAgentID ||
		run.Trigger != "manual" || run.Status != "queued" {
		t.Fatalf("manual run = %+v", run)
	}
	list := decode[scheduleRunsResponse](t, f.request(t, "alice", http.MethodGet, runsPath, nil, http.StatusOK))
	if len(list.Runs) != 1 || list.Runs[0].ID != run.ID {
		t.Fatalf("run history = %+v", list)
	}
}

func TestNotificationChannelRESTLifecycle(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	delivered := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Event string `json:"event"`
		}
		if err := json.UnmarshalRead(r.Body, &payload); err != nil {
			http.Error(w, "bad JSON", http.StatusBadRequest)
			return
		}
		select {
		case delivered <- payload.Event:
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	const path = "/notifications/channels"
	const secret = "channel-signing-secret"
	assertNoChannels(t, f, "alice")
	draft := map[string]any{"name": "Operations", "kind": "webhook", "endpoint": server.URL, "secret": secret}
	response := f.request(t, "alice", http.MethodPost, path, draft, http.StatusCreated)
	channel := decode[notificationChannelResponse](t, response).Channel
	if channel.ID == "" || !channel.Enabled || !channel.HasSecret || strings.Contains(response.Body.String(), secret) {
		t.Fatalf("created channel = %s", response.Body)
	}
	channelPath := path + "/" + channel.ID
	assertNoChannels(t, f, "bob")
	checkCode(t, f.request(t, "bob", http.MethodPut, channelPath, draft, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	checkCode(t, f.request(t, "bob", http.MethodPost, channelPath+"/test", nil, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	checkCode(t, f.request(t, "bob", http.MethodDelete, channelPath, nil, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	response = f.request(t, "alice", http.MethodGet, path, nil, http.StatusOK)
	list := decode[notificationChannelsResponse](t, response)
	if len(list.Channels) != 1 || list.Channels[0].ID != channel.ID || strings.Contains(response.Body.String(), secret) {
		t.Fatalf("listed channels = %s", response.Body)
	}
	tested := decode[notificationChannelResponse](t,
		f.request(t, "alice", http.MethodPost, channelPath+"/test", nil, http.StatusOK)).Channel
	if tested.ID != channel.ID || tested.LastSentAt == nil || tested.LastError != "" {
		t.Fatalf("test channel = %+v", tested)
	}
	select {
	case event := <-delivered:
		if event != "notification.test" {
			t.Errorf("delivery event = %q", event)
		}
	default:
		t.Error("channel test did not deliver an event")
	}
	updated := decode[notificationChannelResponse](t, f.request(t, "alice", http.MethodPut, channelPath, map[string]any{
		"name": "Ops alerts", "target": "ops", "enabled": false, "clearSecret": true,
	}, http.StatusOK)).Channel
	if updated.ID != channel.ID || updated.Name != "Ops alerts" || updated.Target != "ops" ||
		updated.Enabled || updated.HasSecret || updated.Endpoint != channel.Endpoint {
		t.Fatalf("updated channel = %+v", updated)
	}
	f.request(t, "alice", http.MethodDelete, channelPath, nil, http.StatusNoContent)
	assertNoChannels(t, f, "alice")
}

func assertNoChannels(t *testing.T, f pinAgentRESTFixture, owner string) {
	t.Helper()
	list := decode[notificationChannelsResponse](t, f.request(t, owner, http.MethodGet, "/notifications/channels", nil, http.StatusOK))
	if list.Channels == nil || len(list.Channels) != 0 {
		t.Fatalf("%s's channels = %+v", owner, list)
	}
}

func TestNotificationPreferencesREST(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	const path = "/notifications/preferences"
	defaults := decode[notificationPreferencesResponse](t, f.request(t, "alice", http.MethodGet, path, nil, http.StatusOK)).Preferences
	if defaults.OwnerID != "alice" || defaults.QuietHoursEnabled || defaults.Timezone != "UTC" {
		t.Fatalf("default preferences = %+v", defaults)
	}
	saved := decode[notificationPreferencesResponse](t, f.request(t, "alice", http.MethodPut, path, map[string]any{
		"quietHoursEnabled": true, "quietStart": "23:00", "quietEnd": "07:00",
		"timezone": "Asia/Taipei", "minExternalSeverity": "warn", "ownerId": "bob",
	}, http.StatusOK)).Preferences
	if saved.OwnerID != "alice" || !saved.QuietHoursEnabled || saved.QuietStart != "23:00" || saved.QuietEnd != "07:00" ||
		saved.Timezone != "Asia/Taipei" || saved.MinExternalSeverity != "warn" {
		t.Fatalf("saved preferences = %+v", saved)
	}
	persisted := decode[notificationPreferencesResponse](t, f.request(t, "alice", http.MethodGet, path, nil, http.StatusOK)).Preferences
	if persisted != saved {
		t.Fatalf("persisted preferences = %+v, want %+v", persisted, saved)
	}
	bob := decode[notificationPreferencesResponse](t, f.request(t, "bob", http.MethodGet, path, nil, http.StatusOK)).Preferences
	if bob.OwnerID != "bob" || bob.QuietHoursEnabled || bob.Timezone != defaults.Timezone {
		t.Fatalf("Bob's preferences = %+v", bob)
	}
}

func TestNotificationCenterREST(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	const path = "/notifications"
	checkCode(t, f.request(t, "", http.MethodGet, path, nil, http.StatusUnauthorized), "AUTH_REQUIRED")
	checkNotifications(t, f, "alice", "", 0, 0)
	for _, n := range []pinagent.Notification{
		{ID: "alice-one", OwnerID: "alice", Title: "One", Severity: "info"},
		{ID: "alice-two", OwnerID: "alice", Title: "Two", Severity: "warn"},
		{ID: "bob-one", OwnerID: "bob", Title: "Private", Severity: "info"},
	} {
		if _, err := f.db.PinAgents.CreateNotification(t.Context(), n); err != nil {
			t.Fatal(err)
		}
	}
	limited := checkNotifications(t, f, "alice", "?unread=true&limit=1", 1, 2)
	if limited[0].OwnerID != "alice" {
		t.Fatalf("wrong owner in notification center: %+v", limited)
	}
	first := path + "/alice-one"
	checkCode(t, f.request(t, "bob", http.MethodPost, first+"/read", nil, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	checkCode(t, f.request(t, "bob", http.MethodDelete, first, nil, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	f.request(t, "alice", http.MethodPost, first+"/read", nil, http.StatusNoContent)
	unread := checkNotifications(t, f, "alice", "?unread=true", 1, 1)
	if unread[0].ID != "alice-two" || unread[0].ReadAt != nil {
		t.Fatalf("unread notifications = %+v", unread)
	}
	f.request(t, "alice", http.MethodPost, path+"/read-all", nil, http.StatusNoContent)
	checkNotifications(t, f, "alice", "?unread=true", 0, 0)
	f.request(t, "alice", http.MethodDelete, first, nil, http.StatusNoContent)
	all := checkNotifications(t, f, "alice", "", 1, 0)
	if all[0].ID != "alice-two" || all[0].ReadAt == nil {
		t.Fatalf("remaining notifications = %+v", all)
	}
	bob := checkNotifications(t, f, "bob", "", 1, 1)
	if bob[0].ID != "bob-one" {
		t.Fatalf("Bob's notifications = %+v", bob)
	}
}

func checkNotifications(t *testing.T, f pinAgentRESTFixture, owner, query string, size int, unread int64) []pinagent.Notification {
	t.Helper()
	list := decode[notificationsResponse](t, f.request(t, owner, http.MethodGet, "/notifications"+query, nil, http.StatusOK))
	if list.Notifications == nil || len(list.Notifications) != size || list.UnreadCount != unread {
		t.Fatalf("%s's notifications for %q = %+v, want %d items and %d unread", owner, query, list, size, unread)
	}
	return list.Notifications
}

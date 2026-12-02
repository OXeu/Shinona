package main

import (
	"context"
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/OXeu/shinona/internal/adapter/chatops"
	"github.com/OXeu/shinona/internal/adapter/httpauth"
	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/adapter/notify"
	"github.com/OXeu/shinona/internal/adapter/rest"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

func TestPinAgentStartupSettings(t *testing.T) {
	public, private, err := notify.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	otherPublic, _, err := notify.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	zeroScalar := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	for _, row := range []struct {
		name, public, private, subject, longPoll, wantError string
	}{
		{name: "defaults"},
		{name: "configured", public: public, private: private, subject: "https://example.test/contact", longPoll: "true"},
		{name: "only public", public: public, wantError: "must be set together"},
		{name: "only private", private: private, wantError: "must be set together"},
		{name: "malformed public", public: "invalid", private: private, wantError: "invalid VAPID public key"},
		{name: "malformed private", public: public, private: "invalid", wantError: "invalid VAPID private key"},
		{name: "invalid P-256 scalar", public: public, private: zeroScalar, wantError: "invalid VAPID private key"},
		{name: "mismatched pair", public: otherPublic, private: private, wantError: "does not match"},
		{name: "invalid subject", public: public, private: private, subject: "http://example.test", wantError: "SHINONA_VAPID_SUBJECT"},
		{name: "invalid polling flag", longPoll: "sometimes", wantError: "SHINONA_CHATOPS_ENABLE_LONG_POLL"},
	} {
		t.Run(row.name, func(t *testing.T) {
			t.Setenv("SHINONA_VAPID_PUBLIC_KEY", row.public)
			t.Setenv("SHINONA_VAPID_PRIVATE_KEY", row.private)
			t.Setenv("SHINONA_VAPID_SUBJECT", row.subject)
			t.Setenv("SHINONA_CHATOPS_ENABLE_LONG_POLL", row.longPoll)
			config, err := configuredPinAgents(nil)
			if row.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), row.wantError) || strings.Contains(err.Error(), private) {
					t.Fatal("expected a startup validation error with no private key")
				}
				return
			}
			subject := row.subject
			if subject == "" {
				subject = "mailto:shinona@localhost"
			}
			if err != nil || config.vapidPublicKey != row.public || config.vapidPrivateKey != row.private ||
				config.vapidSubject != subject || config.enableLongPoll != (row.longPoll == "true") {
				t.Fatalf("unexpected startup settings: %v", err)
			}
		})
	}
}

func TestChatOpsRuntimeRoutes(t *testing.T) {
	const hookOrigin = "https://hooks.example.test"
	public, private, err := notify.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHINONA_WEBHOOK_ORIGIN", hookOrigin)
	t.Setenv("SHINONA_CHATOPS_ENABLE_LONG_POLL", "true")
	t.Setenv("SHINONA_VAPID_PUBLIC_KEY", public)
	t.Setenv("SHINONA_VAPID_PRIVATE_KEY", private)
	t.Setenv("SHINONA_VAPID_SUBJECT", "mailto:ops@example.test")
	app, db, _ := settingsTestApp(t, nil)
	ctx := t.Context()
	logger := slog.New(slog.DiscardHandler)
	service := run.NewService(db.RunStores(), app.ResolveForAccount, newUUIDString, &run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
	defer service.CloseStepSweeps()
	config := rest.DefaultConfig()
	pins := app.pinAgentServices(ctx, db.PinAgents, service, logger)
	config.PinAgents = pins
	if !pins.ChatOps.EnableLongPoll || pins.ChatOps.Runner != service || pins.ChatOps.Lifetime != ctx ||
		pins.Notifications.WebPush != db.PinAgents || pins.Notifications.VAPIDPublicKey != public ||
		pins.Notifications.VAPIDPrivateKey != private || pins.Notifications.VAPIDSubject != "mailto:ops@example.test" {
		t.Fatal("ChatOps or Web Push runtime settings are missing")
	}
	agent, _, err := pins.Agents.Create(ctx, "alice", pinagent.AgentDraft{Name: new("On call")})
	if err != nil {
		t.Fatal(err)
	}
	issued, err := pins.ChatOps.Create(ctx, agent.OwnerID, agent.ID, chatops.CreateInput{
		Name: "Telegram", Provider: "telegram", BotToken: "test-bot-token", Enabled: new(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(issued.CallbackURL, hookOrigin+"/api/chatops/hooks/cho_") {
		t.Fatal("callback URL did not use the configured webhook origin")
	}
	authHandler := httpauth.NewWithConfig(auth.New(db.Accounts, newUUIDString), app.Auth, httpauth.DefaultLimits(), logger)
	router := newAPIRouter(ctx, service, app.restSettings(), authHandler, logger, config)
	if err := httpserver.RegisterSPA(router, fstest.MapFS{"index.html": {Data: []byte("<html>Shinona</html>")}}); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		method, target, code string
		status               int
	}{
		{http.MethodPost, issued.CallbackURL, "", http.StatusOK},
		{http.MethodPost, hookOrigin + "/api/chatops/hooks/unknown", "CHATOPS_NOT_FOUND", http.StatusNotFound},
		{http.MethodGet, hookOrigin + "/api/chatops/missing", "", http.StatusNotFound},
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequestWithContext(ctx, row.method, row.target, nil))
		if response.Code != row.status || response.Header().Get("X-Shinona-Error-Code") != row.code ||
			strings.Contains(response.Header().Get("Content-Type"), "text/html") {
			t.Errorf("ChatOps %s returned %d and %q, want %d and %q", row.method,
				response.Code, response.Header().Get("X-Shinona-Error-Code"), row.status, row.code)
		}
	}
}

func TestServeRejectsIncompleteVAPIDKeys(t *testing.T) {
	public, _, err := notify.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHINONA_DATABASE", dbtest.DSN(t))
	t.Setenv("SHINONA_ADDR", "127.0.0.1:0")
	t.Setenv("SHINONA_CHATOPS_ENABLE_LONG_POLL", "false")
	t.Setenv("SHINONA_VAPID_PUBLIC_KEY", public)
	t.Setenv("SHINONA_VAPID_PRIVATE_KEY", "")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err = serve(ctx, slog.New(slog.DiscardHandler), nil)
	if err == nil || !strings.Contains(err.Error(), "SHINONA_VAPID_PRIVATE_KEY must be set together") {
		t.Fatalf("serve with incomplete VAPID keys returned %v", err)
	}
}

func TestServeChatOpsShutsDown(t *testing.T) {
	t.Setenv("SHINONA_DATABASE", dbtest.DSN(t))
	t.Setenv("SHINONA_ADDR", "127.0.0.1:0")
	t.Setenv("SHINONA_CHATOPS_ENABLE_LONG_POLL", "true")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stopped := make(chan error, 1)
	ready := make(chan struct{})
	logger := slog.New(chatOpsReadyHandler{Handler: slog.DiscardHandler, ready: ready})
	go func() { stopped <- serve(ctx, logger, nil) }()
	select {
	case <-ready:
	case err := <-stopped:
		t.Fatalf("server stopped before starting ChatOps: %v", err)
	case <-ctx.Done():
		t.Fatal("server did not start")
	}
	cancel()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatalf("server shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not drain ChatOps after cancellation")
	}
}

type chatOpsReadyHandler struct {
	slog.Handler
	ready chan struct{}
}

func (h chatOpsReadyHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h chatOpsReadyHandler) Handle(_ context.Context, record slog.Record) error {
	if record.Message == "shinona API ready" {
		close(h.ready)
	}
	return nil
}

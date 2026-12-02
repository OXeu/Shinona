package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/OXeu/shinona/internal/adapter/httpauth"
	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/adapter/rest"
	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

func TestConfiguredPreview(t *testing.T) {
	for _, key := range []string{"SHINONA_PREVIEW_ORIGIN", "SHINONA_PREVIEW_SIGNING_SECRET", "SHINONA_PREVIEW_DISABLE_WS"} {
		unsetTestEnv(t, key)
	}
	defaults, err := configuredPreview(nil)
	if err != nil || defaults.origin.String() != "" || defaults.signingSecret != nil || defaults.disableWS {
		t.Fatal("unexpected preview defaults")
	}
	for _, tc := range []struct {
		input, origin, secret string
	}{
		{input: "https://preview.example.test:443/", origin: "https://preview.example.test", secret: "617069"},
		{input: "http://preview.example.test:8080", origin: "http://preview.example.test:8080", secret: "raw secret"},
	} {
		cfg, err := configuredPreview(environment{
			"SHINONA_PREVIEW_ORIGIN": tc.input, "SHINONA_PREVIEW_SIGNING_SECRET": tc.secret, "SHINONA_PREVIEW_DISABLE_WS": "true",
		})
		if err != nil || cfg.origin.String() != tc.origin || !cfg.disableWS {
			t.Fatalf("configuration for %s = %s, disableWS = %t, %v", tc.input, cfg.origin.String(), cfg.disableWS, err)
		}
		wantSecret := tc.secret
		if tc.secret == "617069" {
			wantSecret = "api"
		}
		if string(cfg.signingSecret) != wantSecret {
			t.Fatalf("unexpected signing secret for %s", tc.input)
		}
	}
	for _, invalid := range []string{
		"//preview.example.test", "ftp://preview.example.test", "https://user@preview.example.test", "https://preview.example.test/path",
		"https://preview.example.test?query", "https://preview.example.test#", "https://preview.example.test:65536",
	} {
		if _, err := configuredPreview(environment{"SHINONA_PREVIEW_ORIGIN": invalid}); err == nil {
			t.Errorf("accepted invalid preview origin %q", invalid)
		}
	}
	if _, err := configuredPreview(environment{"SHINONA_PREVIEW_DISABLE_WS": "sometimes"}); err == nil {
		t.Error("accepted invalid WebSocket flag")
	}
}

func TestPreviewServiceRequiresDistinctRouteHost(t *testing.T) {
	config := previewSettings{origin: url.URL{Scheme: "https", Host: "preview.example.test"}}
	logger := slog.New(slog.DiscardHandler)
	for _, hosts := range [][2]string{{"preview.example.test", "hooks.example.test"}, {"app.example.test", "preview.example.test"}} {
		if _, err := newPreviewService(config, nil, logger, hosts[0], hosts[1]); err == nil {
			t.Errorf("accepted overlapping preview host with app and webhook hosts %v", hosts)
		}
	}
	config.origin.Host += ":8443"
	service, err := newPreviewService(config, nil, logger, "preview.example.test", "hooks.example.test")
	if err != nil || !service.AllowWebSocket {
		t.Fatalf("preview startup on a separate port failed: %v", err)
	}
}

func TestPreviewRouter(t *testing.T) {
	const previewHost = "preview.example.test:8443"
	const previewOrigin = "https://" + previewHost
	cookie, authentication := previewRouterAuth(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src *")
		_, _ = w.Write([]byte(r.Method + " " + r.URL.Path))
	}))
	defer upstream.Close()
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ name, origin string }{{"sandboxed", ""}, {"isolated", previewOrigin}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SHINONA_PREVIEW_ORIGIN", tc.origin)
			t.Setenv("SHINONA_PREVIEW_SIGNING_SECRET", "617069")
			t.Setenv("SHINONA_PREVIEW_DISABLE_WS", "true")
			handler, access, appHost := previewRouter(t, target, authentication)
			const path = "/api/preview/v1/sessions/session/ports/3000/"
			deny := previewRequest(t, handler, http.MethodGet, path, appHost, nil, "", http.StatusUnauthorized)
			if deny.Header().Get("X-Shinona-Error-Code") != "AUTH_REQUIRED" {
				t.Fatalf("unauthenticated proxy response = %s", deny.Body)
			}
			allowed := previewRequest(t, handler, http.MethodGet, path+"hello", appHost, cookie, "", http.StatusOK)
			const csp = "sandbox allow-scripts allow-forms allow-downloads allow-popups"
			if deny.Header().Get("Content-Security-Policy") != csp || allowed.Header().Get("Content-Security-Policy") != csp ||
				allowed.Body.String() != "GET /hello" {
				t.Fatalf("proxy sandbox CSP = %q, response = %s", allowed.Header().Get("Content-Security-Policy"), allowed.Body)
			}
			previewRequest(t, handler, http.MethodGet, path, appHost, cookie, "websocket", http.StatusNotImplemented)
			previewRequest(t, handler, http.MethodGet, "/api/preview/missing", appHost, nil, "", http.StatusNotFound)
			testIsolatedPreviewRoute(t, handler, appHost, previewHost, tc.origin, access)
		})
	}
}

func testIsolatedPreviewRoute(t *testing.T, handler http.Handler, appHost, previewHost, origin, access string) {
	t.Helper()
	if origin == "" {
		previewRequest(t, handler, http.MethodGet, "/preview/missing", appHost, nil, "", http.StatusNotFound)
		previewRequest(t, handler, http.MethodGet, "/preview/missing", previewHost, nil, "", http.StatusForbidden)
		return
	}
	path, ok := strings.CutPrefix(access, origin)
	if !ok || !strings.HasPrefix(path, "/preview/") {
		t.Fatalf("isolated access URL = %q", access)
	}
	response := previewRequest(t, handler, http.MethodPost, path+"hello", previewHost, nil, "", http.StatusOK)
	if response.Body.String() != "POST /hello" || response.Header().Get("Content-Security-Policy") != "default-src *" {
		t.Fatalf("isolated proxy CSP = %q, response = %s", response.Header().Get("Content-Security-Policy"), response.Body)
	}
	previewRequest(t, handler, http.MethodGet, path, appHost, nil, "", http.StatusNotFound)
	previewRequest(t, handler, http.MethodGet, "/preview/invalid/", previewHost, nil, "", http.StatusUnauthorized)
	previewRequest(t, handler, http.MethodGet, "/preview", previewHost, nil, "", http.StatusNotFound)
	previewRequest(t, handler, http.MethodGet, "/auth/session", previewHost, nil, "", http.StatusNotFound)
}

func previewRouter(t *testing.T, target *url.URL, authentication *httpauth.Handler) (http.Handler, string, string) {
	t.Helper()
	ctx := t.Context()
	logger := slog.New(slog.DiscardHandler)
	origin := &url.URL{Scheme: "https", Host: "app.example.test"}
	configuration, err := configuredPreview(nil)
	if err != nil {
		t.Fatal(err)
	}
	service := run.NewService(run.ServiceStores{}, nil, newUUIDString, &run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
	cfg := rest.DefaultConfig()
	cfg.Preview, err = newPreviewService(configuration, previewRouterInspector{target}, logger, origin.Host, origin.Host)
	if err != nil {
		t.Fatal(err)
	}
	access, err := cfg.Preview.IssueAccess(ctx, "alice", "session", 3000)
	if err != nil {
		t.Fatal(err)
	}
	router := newAPIRouter(ctx, service, rest.Settings{}, authentication, logger, cfg)
	if err := httpserver.RegisterSPA(router, fstest.MapFS{"index.html": {Data: []byte("<title>Shinona</title>")}}); err != nil {
		t.Fatal(err)
	}
	handler := applicationHTTPHandler(router, func() string { return origin.Host }, origin.Host, configuration.origin.Host)
	return handler, access.URL, origin.Host
}

func previewRouterAuth(t *testing.T) (*http.Cookie, *httpauth.Handler) {
	t.Helper()
	ctx := t.Context()
	db, err := sqlstore.Open(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	identity := auth.Identity{Issuer: "https://issuer.example.test", Subject: "alice", Email: "alice@example.test"}
	user, err := db.Accounts.OAuthUser(ctx, identity, "alice")
	if err != nil {
		t.Fatal(err)
	}
	service := auth.New(db.Accounts, newUUIDString)
	token, err := service.StartOAuthSession(ctx, user, identity)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	return &http.Cookie{Name: "shinona_session", Value: token}, httpauth.New(service, nil, true, logger)
}

func previewRequest(t *testing.T, handler http.Handler, method, path, host string, cookie *http.Cookie, upgrade string,
	status int,
) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	req.Host = host
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if upgrade != "" {
		req.Header.Set("Upgrade", upgrade)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != status {
		t.Fatalf("%s %s on %s = %d, want %d: %s", method, path, host, response.Code, status, response.Body)
	}
	return response
}

type previewRouterInspector struct{ endpoint *url.URL }

func (i previewRouterInspector) InspectWorkspace(ctx context.Context, owner, id string,
	inspect func(context.Context, sandbox.Workspace) error,
) error {
	if owner != "alice" || id != "session" {
		return run.ErrSession
	}
	return inspect(ctx, previewRouterWorkspace{endpoint: i.endpoint})
}

type previewRouterWorkspace struct {
	sandbox.Workspace
	endpoint *url.URL
}

func (w previewRouterWorkspace) PreviewTarget(context.Context, int) (sandbox.PreviewTarget, error) {
	return sandbox.PreviewTarget{TargetURL: w.endpoint}, nil
}

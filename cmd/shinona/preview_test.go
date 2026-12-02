package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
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
		if _, err := newPreviewService(config, nil, logger, &url.URL{Scheme: "https", Host: hosts[0]}, hosts[1]); err == nil {
			t.Errorf("accepted overlapping preview host with app and webhook hosts %v", hosts)
		}
	}
	config.origin.Host += ":8443"
	appOrigin := &url.URL{Scheme: "https", Host: "preview.example.test"}
	service, err := newPreviewService(config, nil, logger, appOrigin, "hooks.example.test")
	if err != nil || !service.AllowWebSocket || service.AppScheme != "https" {
		t.Fatalf("preview startup on a separate port failed: %v", err)
	}
}

func TestPreviewRouter(t *testing.T) {
	const appHost = "app.example.test"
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

	for _, tc := range []struct{ name, origin string }{{"direct", ""}, {"isolated", previewOrigin}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SHINONA_PREVIEW_ORIGIN", tc.origin)
			t.Setenv("SHINONA_PREVIEW_SIGNING_SECRET", "617069")
			t.Setenv("SHINONA_PREVIEW_DISABLE_WS", "true")
			handler, access := previewRouter(t, target, authentication, appHost)
			const path = "/api/preview/v1/sessions/session/ports/3000/"
			deny := previewRequest(t, handler, http.MethodGet, path, appHost, nil, "", http.StatusUnauthorized)
			if deny.Header().Get("X-Shinona-Error-Code") != "AUTH_REQUIRED" {
				t.Fatalf("unauthenticated proxy response = %s", deny.Body)
			}
			allowed := previewRequest(t, handler, http.MethodGet, path+"hello", appHost, cookie, "", http.StatusOK)
			if deny.Header().Get("Content-Security-Policy") != "" || allowed.Header().Get("Content-Security-Policy") != "default-src *" ||
				allowed.Body.String() != "GET /hello" {
				t.Fatalf("proxy CSP = %q, response = %s", allowed.Header().Get("Content-Security-Policy"), allowed.Body)
			}
			checkPreviewTrailingSlash(t, handler, appHost, path, cookie)
			previewRequest(t, handler, http.MethodGet, path, appHost, cookie, "websocket", http.StatusNotImplemented)
			previewRequest(t, handler, http.MethodGet, "/api/preview/missing", appHost, nil, "", http.StatusNotFound)
			testIsolatedPreviewRoute(t, handler, appHost, previewHost, tc.origin, access)
		})
	}
}

func TestDirectPreviewNavigation(t *testing.T) {
	t.Setenv("SHINONA_PREVIEW_ORIGIN", "")
	t.Setenv("SHINONA_PREVIEW_DISABLE_WS", "")
	cookie, authentication := previewRouterAuth(t)
	upstream := httptest.NewServer(http.HandlerFunc(navigatingPreviewApp))
	defer upstream.Close()
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(nil)
	handler, mount := previewRouter(t, target, authentication, server.Listener.Addr().String())
	server.Config.Handler = handler
	server.StartTLS()
	defer server.Close()

	client := server.Client()
	client.Jar, err = cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	origin, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	cookie.Path, cookie.Secure, cookie.SameSite = "/", true, http.SameSiteLaxMode
	client.Jar.SetCookies(origin, []*http.Cookie{cookie})
	base := server.URL + mount
	checkPreviewNavigation(t, client, http.MethodGet, base, base+"next", "", "form")
	checkPreviewNavigation(t, client, http.MethodPost, base+"next", base+"dashboard?x=1#top", "name=alice", "dashboard")
	checkPreviewNavigation(t, client, http.MethodGet, base+"back", base, "", "home")
	checkPreviewNavigation(t, client, http.MethodGet, base+"data", base+"data", "", "data")
	if cookies := client.Jar.Cookies(origin); len(cookies) != 1 || cookies[0].Name != cookie.Name || cookies[0].Value != cookie.Value {
		t.Fatal("preview cookies escaped the port mount or replaced the Shinona session")
	}
}

func navigatingPreviewApp(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie("shinona_session"); err == nil {
		http.Error(w, "Shinona session reached the upstream", http.StatusBadRequest)
		return
	}
	app, _ := r.Cookie("app_session")
	switch r.URL.Path {
	case "/":
		if app == nil {
			http.Redirect(w, r, "/next", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "home")
	case "/next":
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, "form")
			return
		}
		if err := r.ParseForm(); err != nil || r.PostForm.Get("name") != "alice" {
			http.Error(w, "Invalid form", http.StatusBadRequest)
			return
		}
		w.Header().Add("Set-Cookie", "app_session=logged-in; Domain=localhost; Path=/; Secure; HttpOnly; SameSite=Lax")
		w.Header().Add("Set-Cookie", "shinona_session=spoofed; Path=/")
		http.Redirect(w, r, "http://localhost:3000/dashboard?x=1#top", http.StatusSeeOther)
	case "/back":
		http.Redirect(w, r, "/", http.StatusFound)
	case "/dashboard", "/data":
		if app == nil || app.Value != "logged-in" {
			http.Error(w, "App session did not reach the upstream", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, strings.TrimPrefix(r.URL.Path, "/"))
	default:
		http.NotFound(w, r)
	}
}

func checkPreviewNavigation(t *testing.T, client *http.Client, method, address, finalURL, body, want string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, address, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK || response.Request.URL.String() != finalURL || string(data) != want {
		t.Fatalf("%s %s ended at %s with status %d and body %q, %v", method, address, response.Request.URL, response.StatusCode, data, err)
	}
	if csp := response.Header.Get("Content-Security-Policy"); csp != "" {
		t.Errorf("preview CSP = %q", csp)
	}
}

func checkPreviewTrailingSlash(t *testing.T, handler http.Handler, host, mount string, cookie *http.Cookie) {
	t.Helper()
	const query = "?next=%2fapp&&value=a+b"
	path := strings.TrimSuffix(mount, "/") + query
	response := previewRequest(t, handler, http.MethodPost, path, host, cookie, "", http.StatusTemporaryRedirect)
	if location := response.Header().Get("Location"); location != mount+query {
		t.Errorf("canonical preview URL = %q, want %q", location, mount+query)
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
	checkPreviewTrailingSlash(t, handler, previewHost, path, nil)
	response := previewRequest(t, handler, http.MethodPost, path+"hello", previewHost, nil, "", http.StatusOK)
	if response.Body.String() != "POST /hello" || response.Header().Get("Content-Security-Policy") != "default-src *" {
		t.Fatalf("isolated proxy CSP = %q, response = %s", response.Header().Get("Content-Security-Policy"), response.Body)
	}
	previewRequest(t, handler, http.MethodGet, path, appHost, nil, "", http.StatusNotFound)
	previewRequest(t, handler, http.MethodGet, "/preview/invalid/", previewHost, nil, "", http.StatusUnauthorized)
	previewRequest(t, handler, http.MethodGet, "/preview", previewHost, nil, "", http.StatusNotFound)
	previewRequest(t, handler, http.MethodGet, "/auth/session", previewHost, nil, "", http.StatusNotFound)
}

func previewRouter(t *testing.T, target *url.URL, authentication *httpauth.Handler, appHost string) (http.Handler, string) {
	t.Helper()
	ctx := t.Context()
	logger := slog.New(slog.DiscardHandler)
	configuration, err := configuredPreview(nil)
	if err != nil {
		t.Fatal(err)
	}
	service := run.NewService(run.ServiceStores{}, nil, newUUIDString, &run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
	cfg := rest.DefaultConfig()
	appOrigin := &url.URL{Scheme: "https", Host: appHost}
	cfg.Preview, err = newPreviewService(configuration, previewRouterInspector{target}, logger, appOrigin, appHost)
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
	handler := applicationHTTPHandler(router, func() string { return appHost }, appHost, configuration.origin.Host)
	return handler, access.URL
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

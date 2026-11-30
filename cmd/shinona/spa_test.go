package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/OXeu/shinona/internal/adapter/httpauth"
	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/adapter/rest"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
)

type stubPasswordHasher struct{}

func (stubPasswordHasher) Hash(string) []byte        { return nil }
func (stubPasswordHasher) Match(string, []byte) bool { return false }

func TestRouterWithEmbeddedSPAPreservesAPIRoutesAndHostChecks(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	service := run.NewService(run.ServiceStores{}, nil, func() string { return "id" }, &run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
	authHandler := httpauth.NewWithConfig(
		auth.New(nil, stubPasswordHasher{}, func() string { return "id" }),
		func() httpauth.Config { return httpauth.Config{} },
		httpauth.DefaultLimits(),
		logger,
	)

	router := newAPIRouter(t.Context(), "https://shinona.example.com", service, nil, authHandler, logger, rest.DefaultConfig())
	fakeAssets := fstest.MapFS{
		"index.html":        {Data: []byte("<!doctype html><title>Shinona</title>")},
		"assets/app-123.js": {Data: []byte("console.log('ok');")},
	}
	if err := httpserver.RegisterSPA(router, fakeAssets); err != nil {
		t.Fatalf("RegisterSPA: %v", err)
	}
	handler := httpserver.AuthenticatedServerTiming(allowedHost(router, func() string { return "shinona.example.com" }))

	do := func(method, target, host string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		req.Host = host
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		return resp
	}

	for _, tc := range []struct {
		target string
		host   string
	}{
		{"/", "127.0.0.1:9000"},
		{"/login", "127.0.0.1:9000"},
		{"/", "shinona.example.com"},
		{"/login", "shinona.example.com"},
	} {
		resp := do(http.MethodGet, tc.target, tc.host)
		if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "<title>Shinona</title>") {
			t.Fatalf("GET %s (Host: %s) = %d %q", tc.target, tc.host, resp.Code, resp.Body.String())
		}
	}

	if resp := do(http.MethodGet, "/assets/app-123.js", "shinona.example.com"); resp.Code != http.StatusOK {
		t.Fatalf("GET /assets/app-123.js = %d", resp.Code)
	}
	if resp := do(http.MethodGet, "/", "evil.example.com"); resp.Code != http.StatusForbidden {
		t.Fatalf("GET / with disallowed host = %d, want 403", resp.Code)
	}
	if resp := do(http.MethodGet, "/auth/session", "shinona.example.com"); resp.Code != http.StatusOK ||
		!strings.Contains(resp.Body.String(), `"user":null`) {
		t.Fatalf("GET /auth/session = %d %s", resp.Code, resp.Body.String())
	}
	if resp := do(http.MethodPost, "/auth/session", "shinona.example.com"); resp.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /auth/session = %d, want 405", resp.Code)
	}
	if resp := do(http.MethodGet, "/api/v1/mode", "shinona.example.com"); resp.Code != http.StatusUnauthorized ||
		!strings.Contains(resp.Body.String(), "AUTH_REQUIRED") {
		t.Fatalf("GET /api/v1/mode = %d %s", resp.Code, resp.Body.String())
	}
	if resp := do(http.MethodGet, "/api/v1/does-not-exist", "shinona.example.com"); resp.Code != http.StatusNotFound {
		t.Fatalf("GET /api/v1/does-not-exist = %d, want 404", resp.Code)
	}
}

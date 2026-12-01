package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/settings"
)

func TestOAuthRoutesOnLookupFailure(t *testing.T) {
	const owner, state, lookupFailure = "owner", "callback-state", "fixture DB failure"
	oauth := NewOAuth(nil, "https://shinona.example.test")
	routes := http.NewServeMux()
	passThrough := func(next http.Handler) http.Handler { return next }
	lookup := func(_ context.Context, account, name string) (settings.MCPServer, bool, error) {
		if account != owner || name != "fixture" {
			t.Fatalf("unexpected lookup for %q / %q", account, name)
		}
		return settings.MCPServer{}, false, errors.New(lookupFailure)
	}
	oauth.Routes(routes, passThrough, passThrough, lookup, false, slog.New(slog.DiscardHandler))
	ctx := auth.WithUser(t.Context(), auth.User{ID: owner})
	for _, path := range []string{"/auth/mcp/start", "/auth/mcp/disconnect"} {
		request := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(`{"name":"fixture"}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		routes.ServeHTTP(response, request)

		var body struct{ Code string }
		err := json.Unmarshal(response.Body.Bytes(), &body)
		if response.Code != http.StatusInternalServerError || body.Code != "SERVICE_UNAVAILABLE" || err != nil ||
			response.Header().Get("X-Shinona-Error-Code") != "SERVICE_UNAVAILABLE" ||
			response.Header().Get("Content-Type") != "application/json; charset=utf-8" ||
			strings.Contains(response.Body.String(), lookupFailure) {
			t.Errorf("%s response = %d %v %s", path, response.Code, response.Header(), response.Body)
		}
	}

	oauth.flows[state] = &oauthFlow{owner: owner, name: "fixture", expires: time.Now().Add(time.Minute)}
	request := httptest.NewRequestWithContext(ctx, http.MethodGet, OAuthCallback+"?state="+state+"&code=example", nil)
	request.AddCookie(&http.Cookie{Name: oauthCookie, Value: state})
	response := httptest.NewRecorder()
	routes.ServeHTTP(response, request)

	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/settings?mcpOAuth=failed" ||
		strings.Contains(response.Body.String(), lookupFailure) {
		t.Fatalf("callback response = %d %v %s", response.Code, response.Header(), response.Body)
	}
	cookies := response.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != oauthCookie || cookies[0].MaxAge >= 0 {
		t.Fatalf("callback did not clear the state cookie: %v", cookies)
	}
	if len(oauth.flows) != 0 {
		t.Fatal("callback did not consume the failed flow")
	}
}

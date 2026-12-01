package mcp

import (
	"context"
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

func TestOAuthCallbackReturnsServiceUnavailableOnLookupFailure(t *testing.T) {
	const owner, state = "owner", "callback-state"
	oauth := NewOAuth(nil, "https://shinona.example.test")
	oauth.flows[state] = &oauthFlow{owner: owner, name: "fixture", expires: time.Now().Add(time.Minute)}
	handler := oauthHandler{
		oauth: oauth, logger: slog.New(slog.DiscardHandler),
		lookup: func(_ context.Context, account, name string) (settings.MCPServer, bool, error) {
			if account != owner || name != "fixture" {
				t.Fatalf("unexpected lookup for %q / %q", account, name)
			}
			return settings.MCPServer{}, false, errors.New("fixture DB failure")
		},
	}

	ctx := auth.WithUser(t.Context(), auth.User{ID: owner})
	request := httptest.NewRequestWithContext(ctx, http.MethodGet, OAuthCallback+"?state="+state+"&code=example", nil)
	request.AddCookie(&http.Cookie{Name: oauthCookie, Value: state})
	response := httptest.NewRecorder()
	handler.callback(response, request)

	if response.Code != http.StatusInternalServerError || !strings.Contains(response.Body.String(), "SERVICE_UNAVAILABLE") ||
		strings.Contains(response.Body.String(), "fixture DB failure") || response.Header().Get("Location") != "" {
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

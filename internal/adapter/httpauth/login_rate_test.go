package httpauth_test

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/OXeu/shinona/internal/adapter/httpauth"
)

func TestOIDCRateLimitsUseTheClientIP(t *testing.T) {
	service, _ := accountFixture(t)
	limits := httpauth.DefaultLimits()
	limits.RateLimitEntries = 3
	handler := httpauth.NewWithConfig(service, func() httpauth.Config {
		return httpauth.Config{OAuth: accountProvider{}, TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}}
	}, limits, slog.New(slog.DiscardHandler))
	mux := http.NewServeMux()
	handler.Routes(mux, func(h http.Handler) http.Handler { return h })

	try := func(peer, forwarded string, allowed bool) {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/auth/oauth/start", nil)
		request.RemoteAddr = peer
		request.Header.Set("X-Forwarded-For", forwarded)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		assertStatus(t, response, http.StatusSeeOther)
		location := response.Header().Get("Location")
		if allowed && !strings.HasPrefix(location, accountIssuer+"/authorize?") || !allowed && location != "/login?oauth=failed" {
			t.Fatalf("OIDC start from %s, forwarded %q: redirected to %q, want allowed = %t", peer, forwarded, location, allowed)
		}
	}
	for i := range 5 {
		try(fmt.Sprintf("192.0.2.1:%d", 1000+i), "", true)
		try("10.0.0.1:4321", "192.0.2.2, 10.0.0.2", true)
	}
	try("192.0.2.1:2345", "192.0.2.3", false)
	try("10.0.0.1:4321", "192.0.2.3, 192.0.2.2, 10.0.0.2", false)
	try("10.0.0.1:4321", "192.0.2.3, 10.0.0.2", true)
	for i := range 5 {
		try(fmt.Sprintf("[2001:db8:1::%x]:4321", i+1), "", true)
	}
	try("[2001:db8:1::10]:4321", "", false)
	// The fourth bucket evicts the least recently used address.
	try("192.0.2.1:4321", "", true)
}

package httpauth_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"testing"

	"github.com/OXeu/center-common/httpsession"
	"github.com/OXeu/center-common/oauth"

	"github.com/OXeu/shinona/internal/adapter/httpauth"
	"github.com/OXeu/shinona/internal/auth"
)

const accountIssuer = "https://account-issuer.example"

type accountProvider struct{}

func (accountProvider) Start(context.Context) (string, oauth.StateCookie, error) {
	state, err := httpsession.RandomToken(16)
	return accountIssuer + "/authorize?state=" + url.QueryEscape(state), oauth.StateCookie{State: state}, err
}

func (accountProvider) Exchange(_ context.Context, code, _ string, _ auth.Flow) (auth.Identity, error) {
	return auth.Identity{Issuer: accountIssuer, Subject: code, Email: "provider@example.test", AvatarURL: tokenAvatar}, nil
}

func oauthAccountHandler(service *auth.Service) *http.ServeMux {
	handler := httpauth.New(service, accountProvider{}, true, slog.New(slog.DiscardHandler))
	mux := http.NewServeMux()
	handler.Routes(mux, http.NewCrossOriginProtection().Handler)
	return mux
}

func TestOAuthCallbackAcceptsLegacyFlowCookie(t *testing.T) {
	service, _ := accountFixture(t)
	mux := oauthAccountHandler(service)
	const state = "legacy-state"
	if err := service.SaveFlow(t.Context(), state, "legacy-nonce", "legacy-verifier", ""); err != nil {
		t.Fatal(err)
	}
	old := &http.Cookie{Name: "shinona_oauth", Value: state, Path: "/auth/oauth"}
	response := perform(t, mux, "GET", "/auth/oauth/callback?code=legacy&state="+url.QueryEscape(state), "", old)
	if got := response.Header().Get("Location"); got != "/" {
		t.Fatalf("callback for a legacy OAuth cookie redirected to %q", got)
	}
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == old.Name && cookie.Path == old.Path && cookie.MaxAge < 0 {
			return
		}
	}
	t.Fatal("legacy OAuth flow cookie was not cleared")
}

func TestDeleteAccountRequiresAdminAndNotifiesOnSuccess(t *testing.T) {
	service, _ := accountFixture(t)
	const email = "deleted@example.test"
	admin, adminCookie := signInAccount(t, service, auth.Identity{Issuer: accountIssuer, Subject: "admin", Email: "admin@example.test"})
	identity := auth.Identity{Issuer: accountIssuer, Subject: "deleted", Email: email}
	member, memberCookie := signInAccount(t, service, identity)
	var deleted string
	handler := httpauth.NewWithConfig(service, func() httpauth.Config {
		return httpauth.Config{AccountDeleted: func(owner string) { deleted = owner }}
	}, httpauth.DefaultLimits(), slog.New(slog.DiscardHandler))
	mux := http.NewServeMux()
	handler.Routes(mux, http.NewCrossOriginProtection().Handler)
	path := "/auth/admin/users/" + member.ID + "/delete"
	assertAccountError(t, perform(t, mux, "POST", path, "{}", memberCookie), http.StatusForbidden, "ADMIN_REQUIRED")
	assertAccountError(t, perform(t, mux, "POST", "/auth/admin/users/"+admin.ID+"/delete", "{}", adminCookie),
		http.StatusForbidden, "ACCOUNT_ADMIN_SELF")
	if deleted != "" {
		t.Fatal("rejected deletion called the hook")
	}
	assertStatus(t, perform(t, mux, "POST", path, "{}", adminCookie), http.StatusNoContent)
	if deleted != member.ID {
		t.Fatal("successful deletion did not notify the account lifecycle hook")
	}
	assertAccountError(t, perform(t, mux, "POST", path, "{}", adminCookie), http.StatusNotFound, "ACCOUNT_NOT_FOUND")
	assertStatus(t, perform(t, mux, "POST", "/auth/account/profile", "{}", memberCookie), http.StatusUnauthorized)
	var listed struct{ Total int }
	response := perform(t, mux, "GET", "/auth/admin/users?search="+url.QueryEscape(email), "", adminCookie)
	assertStatus(t, response, http.StatusOK)
	if err := json.NewDecoder(response.Body).Decode(&listed); err != nil || listed.Total != 0 {
		t.Fatalf("deleted user still listed: %+v, %v", listed, err)
	}
	restored, err := service.OAuthUser(t.Context(), identity)
	if err != nil || restored.ID == member.ID {
		t.Fatalf("deleted OIDC identity was not released: %v", err)
	}
}

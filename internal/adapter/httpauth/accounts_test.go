package httpauth_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"uuid"

	"github.com/OXeu/shinona/internal/adapter/httpauth"
	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/dbtest"
)

func accountFixture(t *testing.T) (*auth.Service, *http.ServeMux) {
	t.Helper()
	repo, err := sqlstore.Open(t.Context(), dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := repo.Close(); err != nil {
			t.Error(err)
		}
	})
	service := auth.New(repo.Accounts, func() string { return uuid.New().String() })
	mux := http.NewServeMux()
	handler := httpauth.New(service, nil, false, slog.New(slog.DiscardHandler))
	handler.Routes(mux, http.NewCrossOriginProtection().Handler)
	return service, mux
}

func accountCookie(t *testing.T, service *auth.Service, user auth.User, identity auth.Identity) *http.Cookie {
	t.Helper()
	token, err := service.StartOAuthSession(t.Context(), user, identity)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: "shinona_session", Value: token}
}

func accountResponse(t *testing.T, response *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	assertStatus(t, response, http.StatusOK)
	var payload map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func assertAccountError(t *testing.T, response *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	assertStatus(t, response, status)
	if got := response.Header().Get("X-Shinona-Error-Code"); got != code {
		t.Fatalf("error code %q, expected %q", got, code)
	}
}

func TestAccountProfileAndAdminAccess(t *testing.T) {
	service, mux := accountFixture(t)
	memberIdentity := auth.Identity{Issuer: accountIssuer, Subject: "member", Email: "member@example.com", AvatarURL: tokenAvatar}
	adminIdentity := auth.Identity{Issuer: accountIssuer, Subject: "admin", Email: "admin@example.com"}
	for _, path := range []string{"/auth/password", "/auth/account/password", "/auth/account/email/start",
		"/auth/account/email/verify", "/auth/account/oauth/link", "/auth/account/oauth/unlink", "/auth/oauth/link"} {
		assertStatus(t, perform(t, mux, "POST", path, "{}"), http.StatusNotFound)
	}
	assertStatus(t, perform(t, mux, "POST", "/auth/admin/users", "{}"), http.StatusMethodNotAllowed)
	admin, adminCookie := signInAccount(t, service, adminIdentity)
	member, memberCookie := signInAccount(t, service, memberIdentity)
	assertAccountError(t, perform(t, mux, "GET", "/auth/admin/users", "", memberCookie), http.StatusForbidden, "ADMIN_REQUIRED")
	assertAccountError(t, perform(t, mux, "POST", "/auth/admin/users/"+admin.ID+"/access", `{"disabled":true}`, memberCookie),
		http.StatusForbidden, "ADMIN_REQUIRED")
	assertAccountError(t, perform(t, mux, "POST", "/auth/admin/users/"+admin.ID+"/access", `{"disabled":true}`, adminCookie),
		http.StatusForbidden, "ACCOUNT_ADMIN_SELF")
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	body := `{"name":"  New Name  ","avatar":"` + base64.StdEncoding.EncodeToString(pngData.Bytes()) + `"}`
	payload := accountResponse(t, perform(t, mux, "POST", "/auth/account/profile", body, memberCookie))
	profile, ok := payload["user"].(map[string]any)
	if !ok || profile["name"] != "New Name" || profile["hasAvatar"] != true {
		t.Fatalf("profile did not update: %+v", payload)
	}
	avatar, ok := profile["avatarUrl"].(string)
	if !ok || avatar == "" {
		t.Fatalf("missing avatar URL: %+v", profile)
	}
	imageResponse := perform(t, mux, "GET", avatar, "", adminCookie)
	assertStatus(t, imageResponse, http.StatusOK)
	if imageResponse.Header().Get("Content-Type") != "image/png" || !bytes.Equal(imageResponse.Body.Bytes(), pngData.Bytes()) {
		t.Fatal("avatar response does not match upload")
	}
	list := accountResponse(t, perform(t, mux, "GET", "/auth/admin/users?search=New+Name", "", adminCookie))
	if list["total"] != float64(1) {
		t.Fatalf("unexpected filtered list: %+v", list)
	}
	literal := accountResponse(t, perform(t, mux, "GET", "/auth/admin/users?search=%25", "", adminCookie))
	if literal["total"] != float64(0) {
		t.Fatal("search interpreted % as a wildcard")
	}
	accessPath := "/auth/admin/users/" + member.ID + "/access"
	assertStatus(t, perform(t, mux, "POST", accessPath, `{"admin":true}`, adminCookie), http.StatusOK)
	assertStatus(t, perform(t, mux, "GET", "/auth/admin/users", "", memberCookie), http.StatusOK)
	assertStatus(t, perform(t, mux, "POST", accessPath, `{"admin":false}`, adminCookie), http.StatusOK)
	assertAccountError(t, perform(t, mux, "GET", "/auth/admin/users", "", memberCookie), http.StatusForbidden, "ADMIN_REQUIRED")
	assertStatus(t, perform(t, mux, "POST", accessPath, `{"disabled":true}`, adminCookie), http.StatusOK)
	assertStatus(t, perform(t, mux, "POST", "/auth/account/profile", body, memberCookie), http.StatusUnauthorized)
	identity := auth.Identity{Issuer: accountIssuer, Subject: "member", Name: "Original", AvatarURL: userInfoAvatar}
	if _, err := service.OAuthUser(t.Context(), identity); err == nil {
		t.Fatal("disabled user could log in via OAuth")
	}
	assertStatus(t, perform(t, mux, "POST", accessPath, `{"disabled":false}`, adminCookie), http.StatusOK)
	restored, err := service.OAuthUser(t.Context(), identity)
	if err != nil || restored.Name != "New Name" {
		t.Fatalf("custom profile did not survive OAuth login: %+v, %v", restored, err)
	}
	restoredCookie := accountCookie(t, service, restored, identity)
	assertAvatar(t, mux, restoredCookie, member.ID, avatar)
	assertStatus(t, perform(t, mux, "POST", "/auth/account/profile", `{"name":"New Name","removeAvatar":true}`, restoredCookie), http.StatusOK)
	assertAvatar(t, mux, restoredCookie, member.ID, userInfoAvatar)
	assertStatus(t, perform(t, mux, "GET", avatar, "", adminCookie), http.StatusNotFound)
}

func signInAccount(t *testing.T, service *auth.Service, identity auth.Identity) (auth.User, *http.Cookie) {
	t.Helper()
	user, err := service.OAuthUser(t.Context(), identity)
	if err != nil {
		t.Fatal(err)
	}
	return user, accountCookie(t, service, user, identity)
}

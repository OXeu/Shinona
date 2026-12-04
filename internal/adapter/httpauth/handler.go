// Package httpauth exposes the authentication service over HTTP.
package httpauth

import (
	"context"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"time"

	"github.com/OXeu/center-common/httpsession"
	"github.com/OXeu/center-common/oauth"
	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/timing"
)

const sessionCookie = "shinona_session"
const flowCookie = "shinona_oauth_flow"
const legacyFlowCookie = "shinona_oauth"

type OAuthProvider interface {
	Start(context.Context) (string, oauth.StateCookie, error)
	Exchange(context.Context, string, string, auth.Flow) (auth.Identity, error)
}

type Config struct {
	OAuth          OAuthProvider
	Secure         bool
	FlowVersion    string
	AccountDeleted func(string)
	TrustedProxies []netip.Prefix
}

type Limits struct {
	RateLimitEntries int
}

func DefaultLimits() Limits {
	return Limits{RateLimitEntries: 8192}
}

type Handler struct {
	service   *auth.Service
	config    func() Config
	logger    *slog.Logger
	oauthRate requestRate[netip.Addr]
}

func New(service *auth.Service, oauth OAuthProvider, secure bool, logger *slog.Logger) *Handler {
	return NewWithConfig(service, func() Config { return Config{OAuth: oauth, Secure: secure} }, DefaultLimits(), logger)
}

func NewWithConfig(service *auth.Service, config func() Config, limits Limits, logger *slog.Logger) *Handler {
	defaults := DefaultLimits()
	if limits.RateLimitEntries <= 0 {
		limits.RateLimitEntries = defaults.RateLimitEntries
	}
	return &Handler{
		service: service, config: config, logger: logger,
		oauthRate: newRequestRate[netip.Addr](limits.RateLimitEntries),
	}
}

func (h *Handler) Routes(mux httpserver.Routes, post func(http.Handler) http.Handler) {
	mux.HandleFunc("GET /auth/session", h.session)
	mux.Handle("POST /auth/logout", post(http.HandlerFunc(h.logout)))
	mux.HandleFunc("GET /auth/oauth/start", h.oauthStart)
	mux.HandleFunc("GET /auth/oauth/callback", h.oauthCallback)
	h.accountRoutes(mux, post)
}

func (h *Handler) RequireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if request := h.authenticated(w, r); request != nil {
			next.ServeHTTP(w, request)
		}
	})
}

func (h *Handler) RequireGinUser(c *gin.Context) {
	request := h.authenticated(c.Writer, c.Request)
	if request == nil {
		c.Abort()
		return
	}
	c.Request = request
	c.Next()
}

func (h *Handler) authenticated(w http.ResponseWriter, r *http.Request) *http.Request {
	w.Header().Set("Cache-Control", "no-store")
	user, err := h.SessionUser(r)
	if err != nil {
		h.failure(w, err)
		return nil
	}
	if user == nil {
		httpserver.WriteError(w, http.StatusUnauthorized, "AUTH_REQUIRED", "Sign in required.")
		return nil
	}
	httpserver.AllowBusinessTiming(w)
	return r.WithContext(auth.WithUser(r.Context(), *user))
}

type sessionResponse struct {
	User         *userResponse `json:"user"`
	OAuthEnabled bool          `json:"oauthEnabled"`
}

type userResponse struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	Name      string `json:"name"`
	AvatarURL string `json:"avatarUrl,omitempty"`
	HasAvatar bool   `json:"hasAvatar"`
	Admin     bool   `json:"admin"`
	Disabled  bool   `json:"disabled"`
}

func publicUser(user auth.User) userResponse {
	avatarURL := user.AvatarURL
	if user.AvatarVersion != "" {
		avatarURL = "/auth/account/avatar/" + url.PathEscape(user.ID) + "/" + url.PathEscape(user.AvatarVersion)
	}
	return userResponse{ID: user.ID, Email: user.Email, Name: user.Name,
		AvatarURL: avatarURL, HasAvatar: user.AvatarVersion != "", Admin: user.Admin, Disabled: user.Disabled}
}

func (h *Handler) respond(w http.ResponseWriter, user *auth.User) {
	payload := sessionResponse{OAuthEnabled: h.config().OAuth != nil}
	if user != nil {
		account := publicUser(*user)
		payload.User = &account
	}
	h.writeJSON(w, payload)
}

func (h *Handler) writeJSON(w http.ResponseWriter, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := httpserver.WriteJSON(w, http.StatusOK, payload); err != nil {
		h.logger.Debug("write auth response", "error", err)
	}
}

func (h *Handler) session(w http.ResponseWriter, r *http.Request) {
	user, err := h.SessionUser(r)
	if err != nil {
		h.failure(w, err)
		return
	}
	h.respond(w, user)
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if err := h.service.EndSession(r.Context(), readCookie(r, sessionCookie)); err != nil {
		h.failure(w, err)
		return
	}
	httpsession.ClearCookie(w, sessionCookie, h.config().Secure)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) oauthStart(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	config := h.config()
	if config.OAuth == nil || !h.oauthRate.allow(loginAddress(r, config.TrustedProxies), time.Now()) {
		http.Redirect(w, r, "/login?oauth=failed", http.StatusSeeOther)
		return
	}
	if err := h.cancelPreviousOAuthFlow(r); err != nil {
		h.failure(w, err)
		return
	}
	redirect, flow, err := config.OAuth.Start(r.Context())
	if err != nil {
		h.logger.Warn("OAuth start failed", "failure", httpserver.OAuthFailure(err))
		h.redirectOAuthResult(w, r, err)
		return
	}
	err = h.service.SaveFlow(r.Context(), flow.State, flow.Nonce, flow.Verifier, config.FlowVersion)
	if err != nil {
		h.failure(w, err)
		return
	}
	h.writeOAuthFlowCookie(w, r, flow.State, int(auth.FlowLifetime.Seconds()))
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

func oauthFlowCookie(r *http.Request) string {
	if current := readCookie(r, flowCookie); current != "" {
		return current
	}
	return readCookie(r, legacyFlowCookie)
}

func (h *Handler) writeOAuthFlowCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	h.cookie(w, flowCookie, "/auth", value, maxAge)
	// Complete or replace flows that were issued before the account route moved.
	if readCookie(r, legacyFlowCookie) != "" {
		h.cookie(w, legacyFlowCookie, "/auth/oauth", "", -1)
	}
}

func (h *Handler) cancelPreviousOAuthFlow(r *http.Request) error {
	previous := oauthFlowCookie(r)
	if previous == "" {
		return nil
	}
	_, err := h.service.ConsumeFlow(r.Context(), previous)
	return err
}

func (h *Handler) oauthCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	state := r.URL.Query().Get("state")
	config := h.config()
	cookie := oauthFlowCookie(r)
	if httpsession.VerifyCSRF(cookie, state) != nil {
		h.redirectOAuthResult(w, r, auth.ErrOIDCIdentity)
		return
	}
	h.writeOAuthFlowCookie(w, r, "", -1)
	err := h.finishOAuth(w, r, state, config)
	if err != nil {
		h.logger.Warn("OAuth callback failed", "failure", httpserver.OAuthFailure(err))
	}
	h.redirectOAuthResult(w, r, err)
}

func (h *Handler) redirectOAuthResult(w http.ResponseWriter, r *http.Request, err error) {
	target := "/"
	if err != nil {
		target = "/login?oauth=failed"
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (h *Handler) finishOAuth(w http.ResponseWriter, r *http.Request, state string, config Config) error {
	ctx := r.Context()
	flow, err := h.service.ConsumeFlow(ctx, state)
	if err != nil {
		return err
	}
	code := r.URL.Query().Get("code")
	if config.OAuth == nil || flow == nil || code == "" || flow.Version != config.FlowVersion {
		return auth.ErrOIDCIdentity
	}
	identity, err := config.OAuth.Exchange(ctx, code, state, *flow)
	if err != nil {
		return err
	}
	user, err := h.service.OAuthUser(ctx, identity)
	if err != nil {
		return err
	}
	return h.signIn(w, r, user, identity)
}

func (h *Handler) signIn(w http.ResponseWriter, r *http.Request, user auth.User, identity auth.Identity) error {
	if err := h.service.EndSession(r.Context(), readCookie(r, sessionCookie)); err != nil {
		return err
	}
	token, err := h.service.StartOAuthSession(r.Context(), user, identity)
	if err != nil {
		return err
	}
	httpsession.SetCookie(w, sessionCookie, token, time.Now().Add(auth.SessionLifetime), h.config().Secure)
	return nil
}

// SessionUser resolves the current cookie, including expiry and revocation.
func (h *Handler) SessionUser(r *http.Request) (*auth.User, error) {
	defer timing.Start(r.Context(), "auth_session")()
	return h.service.SessionUser(r.Context(), readCookie(r, sessionCookie))
}

func (h *Handler) cookie(w http.ResponseWriter, name, path, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: path, MaxAge: maxAge,
		HttpOnly: true, Secure: h.config().Secure, SameSite: http.SameSiteLaxMode,
	})
}

func (h *Handler) failure(w http.ResponseWriter, err error) {
	h.logger.Error("authentication request failed", "error", err)
	httpserver.WriteError(w, http.StatusInternalServerError, "AUTH_UNAVAILABLE", "Authentication is unavailable.")
}

func readCookie(r *http.Request, name string) string {
	cookie, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return cookie.Value
}

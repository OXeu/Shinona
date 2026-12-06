package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/OXeu/shinona/internal/settings"
)

const (
	oauthRefreshTimeout    = 12 * time.Second
	oauthGrantWriteTimeout = 5 * time.Second
)

type oauthGrant struct {
	Fingerprint      [sha256.Size]byte
	Resource, Issuer string
	RequireIssuer    bool
	Config           oauth2.Config
	Token            *oauth2.Token
}

func (o *OAuth) grant(ctx context.Context, owner string, server settings.MCPServer) (oauthGrant, []byte, error) {
	data, err := o.store.MCPGrant(ctx, owner, server.Name)
	if err != nil {
		return oauthGrant{}, nil, err
	}
	grant, err := o.decodeGrant(server, data)
	return grant, data, err
}

func (o *OAuth) decodeGrant(server settings.MCPServer, data []byte) (oauthGrant, error) {
	var grant oauthGrant
	if len(data) == 0 || json.Unmarshal(data, &grant) != nil || grant.Token == nil ||
		grant.Fingerprint != fingerprint(server) || grant.Config.RedirectURL != o.redirect {
		return oauthGrant{}, ErrOAuthRequired
	}
	return grant, nil
}

func (o *OAuth) ConnectedServers(ctx context.Context, owner string, servers settings.MCPConfig) (map[string]bool, error) {
	names := make([]string, 0, len(servers))
	for _, server := range servers {
		if server.OAuth != nil {
			names = append(names, server.Name)
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	grants, err := o.store.MCPGrants(ctx, owner, names)
	if err != nil {
		return nil, err
	}
	connected := make(map[string]bool, len(grants))
	for _, server := range servers {
		if grant, err := o.decodeGrant(server, grants[server.Name]); err == nil && grant.usable() {
			connected[server.Name] = true
		}
	}
	return connected, nil
}

func (g oauthGrant) usable() bool {
	return validBearer(g.Token) && (g.Token.Valid() || g.Token.RefreshToken != "")
}

func (o *OAuth) Token(ctx context.Context, owner string, server settings.MCPServer) (*oauth2.Token, error) {
	grant, _, err := o.grant(ctx, owner, server)
	if err != nil {
		return nil, err
	}
	if !grant.usable() {
		return nil, ErrOAuthRequired
	}
	if grant.Token.Valid() {
		return grant.Token, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	config := fingerprint(server)
	result := o.refreshing.DoChan(owner+"\x00"+string(config[:]), func() (any, error) {
		// Once an issuer rotates the refresh token, save the replacement
		// even if the caller has stopped waiting for it.
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), oauthRefreshTimeout)
		defer cancel()
		return o.refresh(refreshCtx, owner, server)
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case refreshed := <-result:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if refreshed.Err != nil {
			return nil, refreshed.Err
		}
		return refreshed.Val.(*oauth2.Token), nil
	}
}

func (o *OAuth) refresh(ctx context.Context, owner string, server settings.MCPServer) (*oauth2.Token, error) {
	// Another refresh may have saved a new token since the caller read the
	// expired grant. Check again before contacting the issuer.
	grant, previous, err := o.grant(ctx, owner, server)
	if err != nil {
		return nil, err
	}
	if !grant.usable() {
		return nil, ErrOAuthRequired
	}
	if grant.Token.Valid() {
		return grant.Token, nil
	}
	allowPrivate := o.allowsPrivate(ctx, owner)
	token, err := grant.refreshToken(ctx, oauthHTTP(server.URL, allowPrivate))
	if err != nil {
		return o.refreshFailure(ctx, owner, server, previous, err)
	}
	if !validBearer(token) {
		return nil, ErrOAuthRequired
	}
	grant.Token = token
	data, err := json.Marshal(grant)
	if err != nil {
		return nil, err
	}
	// The issuer may already have invalidated the old refresh token. Give
	// the conditional write its own deadline after the exchange completes.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), oauthGrantWriteTimeout)
	defer cancel()
	saved, err := o.store.ReplaceMCPGrant(save, owner, server.Name, previous, data)
	if err != nil {
		return nil, err
	}
	if !saved {
		return o.currentToken(save, owner, server)
	}
	return token, nil
}

func (o *OAuth) refreshFailure(ctx context.Context, owner string, server settings.MCPServer,
	previous []byte, err error,
) (*oauth2.Token, error) {
	if failure, ok := errors.AsType[*oauth2.RetrieveError](err); ok {
		slog.WarnContext(ctx, "MCP OAuth refresh rejected", "server", server.Name, "status", failure.Response.StatusCode)
		if failure.ErrorCode == "invalid_grant" {
			return o.deleteRejectedGrant(ctx, owner, server, previous)
		}
	} else {
		if requestErr, ok := errors.AsType[*url.Error](err); ok {
			err = requestErr.Err
		}
		slog.WarnContext(ctx, "MCP OAuth refresh failed", "server", server.Name, "error", err)
	}
	return nil, fmt.Errorf("could not refresh MCP OAuth for %s", server.Name)
}

func (o *OAuth) deleteRejectedGrant(ctx context.Context, owner string, server settings.MCPServer,
	previous []byte,
) (*oauth2.Token, error) {
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), oauthGrantWriteTimeout)
	defer cancel()
	deleted, err := o.store.DeleteMCPGrantIfUnchanged(save, owner, server.Name, previous)
	if err != nil {
		return nil, err
	}
	if !deleted {
		return o.currentToken(save, owner, server)
	}
	return nil, ErrOAuthRequired
}

// A refresh can lose its write to a disconnect or a newer authorization.
func (o *OAuth) currentToken(ctx context.Context, owner string, server settings.MCPServer) (*oauth2.Token, error) {
	grant, _, err := o.grant(ctx, owner, server)
	if err != nil {
		return nil, err
	}
	if !grant.Token.Valid() || !validBearer(grant.Token) {
		return nil, ErrOAuthRequired
	}
	return grant.Token, nil
}

func fingerprint(server settings.MCPServer) [sha256.Size]byte {
	encoded, _ := json.Marshal(server)
	return sha256.Sum256(encoded)
}

func validBearer(token *oauth2.Token) bool {
	return token != nil && token.AccessToken != "" && strings.EqualFold(token.Type(), "Bearer") &&
		!strings.ContainsAny(token.AccessToken, "\x00\r\n")
}

func (o *OAuth) transport(owner string, server settings.MCPServer, base http.RoundTripper) http.RoundTripper {
	return oauthTransport{oauth: o, owner: owner, server: server, base: base}
}

type oauthTransport struct {
	oauth  *OAuth
	owner  string
	server settings.MCPServer
	base   http.RoundTripper
}

func (t oauthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.String() != t.server.URL {
		return nil, errors.New("MCP OAuth token can only be used at the configured endpoint")
	}
	token, err := t.oauth.Token(req.Context(), t.owner, t.server)
	if err != nil {
		return nil, err
	}
	return tokenTransport{base: t.base, token: token.AccessToken}.RoundTrip(req)
}

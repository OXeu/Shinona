package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/sync/singleflight"

	"github.com/OXeu/shinona/internal/keylock"
	"github.com/OXeu/shinona/internal/settings"
	"github.com/OXeu/shinona/internal/timing"
)

const (
	OAuthCallback      = "/auth/mcp/callback"
	OAuthMetadata      = "/auth/mcp/client.json"
	OAuthFlowLifetime  = 10 * time.Minute
	maxOAuthFlows      = 256
	maxFlowsPerOwner   = 8
	oauthFinishTimeout = 12 * time.Second
)

var (
	ErrOAuthRequired       = errors.New("connect this MCP server in Settings")
	ErrOAuthClientRequired = errors.New("this MCP server does not offer automatic OAuth client registration")
	ErrOAuthFlow           = errors.New("MCP OAuth sign-in expired or was cancelled")
	errOAuthServerNotFound = errors.New("MCP OAuth server not found")
)

type OAuthStore interface {
	MCPGrant(ctx context.Context, owner, server string) ([]byte, error)
	MCPGrants(ctx context.Context, owner string, servers []string) (map[string][]byte, error)
	SaveMCPGrant(ctx context.Context, owner, server string, data []byte) error
	ReplaceMCPGrant(ctx context.Context, owner, server string, previous, data []byte) (bool, error)
	DeleteMCPGrantIfUnchanged(ctx context.Context, owner, server string, previous []byte) (bool, error)
	DeleteMCPGrant(ctx context.Context, owner, server string) error
}

type oauthServerLookup func(context.Context, string, string) (settings.MCPServer, bool, error)

type OAuth struct {
	store          OAuthStore
	redirect       string
	clientMetadata string
	allowPrivate   func(context.Context, string) bool
	mu             sync.Mutex
	flows          map[string]*oauthFlow
	refreshing     singleflight.Group
	accountChanges keylock.Locks[string]
}

type oauthFlow struct {
	owner, name, verifier string
	expires               time.Time
	grant                 oauthGrant
	cancelPending         context.CancelCauseFunc
}

func NewOAuth(store OAuthStore, origin string) *OAuth {
	flow := &OAuth{store: store, redirect: origin + OAuthCallback, flows: make(map[string]*oauthFlow)}
	if strings.HasPrefix(origin, "https://") {
		flow.clientMetadata = origin + OAuthMetadata
	}
	return flow
}

// SetAllowPrivate configures owner-specific endpoint access before OAuth is used.
func (o *OAuth) SetAllowPrivate(allow func(context.Context, string) bool) {
	o.allowPrivate = allow
}

func (o *OAuth) allowsPrivate(ctx context.Context, owner string) bool {
	return owner != "" && o.allowPrivate != nil && o.allowPrivate(ctx, owner)
}

func (o *OAuth) ClientMetadata() map[string]any {
	if o.clientMetadata == "" {
		return nil
	}
	return map[string]any{
		"client_id": o.clientMetadata, "client_name": "Shinona", "application_type": "web", "redirect_uris": []string{o.redirect},
		"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
		"token_endpoint_auth_method": "none",
	}
}

func (o *OAuth) Start(ctx context.Context, owner, name, previous string, lookup oauthServerLookup) (string, string, error) {
	if owner == "" {
		return "", "", ErrOAuthFlow
	}
	ctx, cancelPending := context.WithCancelCause(ctx)
	defer cancelPending(nil)
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	state := oauth2.GenerateVerifier()
	flow := &oauthFlow{owner: owner, name: name, verifier: oauth2.GenerateVerifier(), cancelPending: cancelPending}
	server, err := o.reserveFlow(ctx, state, previous, flow, lookup)
	if err != nil {
		return "", "", err
	}
	allowPrivate := o.allowsPrivate(ctx, owner)
	grant, err := discoverOAuth(ctx, server, o.redirect, o.clientMetadata, allowPrivate)
	o.mu.Lock()
	defer o.mu.Unlock()
	if cause := context.Cause(ctx); cause != nil {
		err = cause
	}
	if err != nil {
		delete(o.flows, state)
		return "", "", err
	}
	grant.Fingerprint = fingerprint(server)
	flow.cancelPending = nil
	flow.expires = time.Now().Add(OAuthFlowLifetime)
	flow.grant = grant
	return state, grant.Config.AuthCodeURL(state, oauth2.S256ChallengeOption(flow.verifier),
		oauth2.SetAuthURLParam("resource", grant.Resource)), nil
}

func (o *OAuth) reserveFlow(ctx context.Context, state, previous string, incoming *oauthFlow,
	lookup oauthServerLookup,
) (settings.MCPServer, error) {
	// A settings edit must finish before the lookup, or see this reservation
	// when it invalidates existing flows. Discovery runs after releasing it.
	release, err := o.accountChanges.Acquire(ctx, incoming.owner, true)
	if err != nil {
		return settings.MCPServer{}, err
	}
	defer release()
	server, ok, err := lookup(ctx, incoming.owner, incoming.name)
	if err != nil {
		return settings.MCPServer{}, err
	}
	if err := ctx.Err(); err != nil {
		return settings.MCPServer{}, err
	}
	if !ok || server.OAuth == nil {
		return settings.MCPServer{}, errOAuthServerNotFound
	}
	now := time.Now()
	o.mu.Lock()
	defer o.mu.Unlock()
	owned := 0
	for key, flow := range o.flows {
		replaced := key == previous && flow.owner == incoming.owner
		if flow.cancelPending == nil && (!now.Before(flow.expires) || replaced) {
			delete(o.flows, key)
			continue
		}
		if replaced {
			flow.cancelPending(ErrOAuthFlow)
		}
		if flow.owner == incoming.owner {
			owned++
		}
	}
	if owned >= maxFlowsPerOwner || len(o.flows) >= maxOAuthFlows {
		return settings.MCPServer{}, errors.New("MCP OAuth sign-in is busy")
	}
	o.flows[state] = incoming
	return server, nil
}

func (o *OAuth) takeFlow(owner, state string, cancelPending context.CancelCauseFunc) *oauthFlow {
	o.mu.Lock()
	defer o.mu.Unlock()
	flow := o.flows[state]
	if flow == nil || flow.owner != owner || flow.cancelPending != nil || !time.Now().Before(flow.expires) {
		return nil
	}
	flow.cancelPending = cancelPending
	return flow
}

func (o *OAuth) Finish(ctx context.Context, owner, state, code, issuer string, lookup oauthServerLookup) error {
	ctx, cancel := context.WithTimeout(ctx, oauthFinishTimeout)
	defer cancel()
	ctx, cancelPending := context.WithCancelCause(ctx)
	defer cancelPending(nil)
	flow := o.takeFlow(owner, state, cancelPending)
	if flow == nil {
		return ErrOAuthFlow
	}
	defer func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		delete(o.flows, state)
	}()
	grant := flow.grant
	server, ok, err := lookup(ctx, owner, flow.name)
	if err != nil {
		return err
	}
	if !ok || grant.Fingerprint != fingerprint(server) || code == "" ||
		((grant.RequireIssuer || issuer != "") && issuer != grant.Issuer) {
		return ErrOAuthFlow
	}
	allowPrivate := o.allowsPrivate(ctx, owner)
	exchange := timing.Start(ctx, "mcp_oauth_token_exchange")
	token, err := grant.Config.Exchange(context.WithValue(ctx, oauth2.HTTPClient, oauthHTTP(server.URL, allowPrivate)), code,
		oauth2.VerifierOption(flow.verifier), oauth2.SetAuthURLParam("resource", grant.Resource))
	exchange()
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if err != nil {
		return err
	}
	if !token.Valid() || !validBearer(token) {
		return errors.New("the MCP OAuth server did not return a usable bearer token")
	}
	grant.Token = token
	data, err := json.Marshal(grant)
	if err != nil {
		return err
	}
	release, err := o.accountChanges.Acquire(ctx, owner, false)
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		return err
	}
	defer release()
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	current, ok, err := lookup(ctx, owner, flow.name)
	if err != nil {
		return err
	}
	if !ok || fingerprint(current) != grant.Fingerprint {
		return ErrOAuthFlow
	}
	defer timing.Start(ctx, "mcp_oauth_save_grant")()
	return o.store.SaveMCPGrant(ctx, owner, flow.name, data)
}

func (o *OAuth) Disconnect(ctx context.Context, owner, name string) error {
	return o.disconnect(ctx, owner, name, nil)
}

func (o *OAuth) disconnect(ctx context.Context, owner, name string, lookup oauthServerLookup) error {
	defer timing.Start(ctx, "mcp_oauth_disconnect")()
	return o.ApplyServerChanges(ctx, owner, func() ([]string, error) {
		if lookup != nil {
			server, ok, err := lookup(ctx, owner, name)
			if err != nil {
				return nil, err
			}
			if !ok || server.OAuth == nil {
				return nil, errOAuthServerNotFound
			}
		}
		return []string{name}, o.store.DeleteMCPGrant(ctx, owner, name)
	})
}

// ApplyServerChanges coordinates settings changes with in-flight callbacks.
// The commit saves the settings and deletes grants for the invalidated names.
func (o *OAuth) ApplyServerChanges(ctx context.Context, owner string, commit func() ([]string, error)) error {
	release, err := o.accountChanges.Acquire(ctx, owner, false)
	if err != nil {
		return err
	}
	defer release()
	names, err := commit()
	if err != nil || len(names) == 0 {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for state, flow := range o.flows {
		if flow.owner == owner && slices.Contains(names, flow.name) {
			if flow.cancelPending != nil {
				// Keep the reservation until the request returns so canceled
				// requests continue to count against the concurrency limit.
				flow.cancelPending(ErrOAuthFlow)
			} else {
				delete(o.flows, state)
			}
		}
	}
	return nil
}

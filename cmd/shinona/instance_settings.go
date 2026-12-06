package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OXeu/shinona/internal/adapter/e2b"
	"github.com/OXeu/shinona/internal/adapter/httpauth"
	"github.com/OXeu/shinona/internal/adapter/oidc"
	"github.com/OXeu/shinona/internal/adapter/rest"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/settings"
)

// instanceSettings builds the live service configuration from a committed revision.
type instanceSettings struct {
	repo          settings.Repository
	defaults      settings.Values
	origin        *url.URL
	e2bHTTP       *http.Client
	e2bStore      e2b.WorkspaceStore
	e2bCleanup    time.Duration
	e2bLeases     e2b.ProjectLeases
	buildSSH      func(settings.Values) (sandbox.Provider, error)
	agent         func(context.Context, string) (run.Agent, error)
	validateAgent func(context.Context, string) error
	current       atomic.Pointer[runtimeConfig]
	checkedAt     atomic.Int64
	refreshing    atomic.Bool
	refreshMu     sync.Mutex
	refreshes     sync.WaitGroup
	closed        bool // guarded by refreshMu
}

type runtimeConfig struct {
	revision          int64
	overrides         settings.Values
	values            settings.Values
	auth              httpauth.Config
	e2b               run.Target
	ssh               run.Target
	allowAdminPrivate bool
}

var _ rest.InstanceSettings = (*instanceSettings)(nil)

func (r *instanceSettings) initialize(ctx context.Context) error {
	for {
		stored, err := r.repo.SettingOverrides(ctx)
		if err != nil {
			return err
		}
		overrides, err := settings.Apply(stored.Values, nil)
		if err != nil {
			return err
		}
		next, err := r.prepare(ctx, overrides, nil)
		if err != nil {
			return err
		}
		next.revision = stored.Revision
		if len(overrides) != len(stored.Values) {
			saved, err := r.repo.SaveSettingOverrides(ctx, stored.Revision, overrides)
			if err != nil {
				return err
			}
			if !saved {
				continue
			}
			next.revision++
		}
		r.current.Store(next)
		r.checkedAt.Store(time.Now().UnixNano())
		return nil
	}
}

func (r *instanceSettings) prepare(ctx context.Context, overrides settings.Values, previous *runtimeConfig) (*runtimeConfig, error) {
	values := settings.Effective(r.defaults, overrides)
	allowAdminPrivate, err := allowAdminPrivateEndpoints(values)
	if err != nil {
		return nil, err
	}
	values[settings.AllowAdminPrivateEndpoints] = strconv.FormatBool(allowAdminPrivate)
	e2bDefaults, err := e2bSandboxDefaults(values)
	if err != nil {
		return nil, err
	}
	e2bTarget := run.Target{Name: sandbox.ProviderE2B, Defaults: e2bDefaults, ResolveAgent: r.agent, ValidateAgent: r.validateAgent}
	sshTarget := run.Target{Name: sandbox.ProviderSSH, ResolveAgent: r.agent, ValidateAgent: r.validateAgent,
		Defaults: run.ProjectSandboxConfig{Template: values[settings.SSHTemplate]}}
	if previous != nil && sameSettings(previous.values, values, settings.E2BAPIKey, settings.E2BTemplate,
		settings.E2BBaseURL, settings.E2BProxyURL, settings.E2BDomain, settings.E2BTimeout, settings.E2BOnTimeout,
		settings.E2BAPIVersion, settings.E2BWorkspaceUser, settings.E2BWorkDirectory) {
		e2bTarget.Provider = previous.e2b.Provider
	} else {
		e2bTarget.Provider, err = e2bSandboxProvider(values, e2bDefaults, r.e2bHTTP, r.e2bStore, r.e2bCleanup, &r.e2bLeases)
		if err != nil {
			return nil, err
		}
	}
	if previous != nil && sameSettings(previous.values, values, settings.SSHAddress, settings.SSHUser,
		settings.SSHKeyPath, settings.SSHHostFingerprint, settings.SSHTemplate) {
		sshTarget.Provider = previous.ssh.Provider
	} else {
		sshTarget.Provider, err = r.buildSSH(values)
		if err != nil {
			return nil, err
		}
	}
	var oauth httpauth.OAuthProvider
	if previous != nil && sameSettings(previous.values, values, settings.OAuthIssuer, settings.OAuthClientID, settings.OAuthSecret,
		settings.AllowAdminPrivateEndpoints) {
		oauth = previous.auth.OAuth
	} else {
		oauth, err = oauthProvider(ctx, values, r.origin, allowAdminPrivate)
		if err != nil {
			return nil, err
		}
	}
	fingerprint := sha256.Sum256([]byte(strings.Join([]string{
		r.origin.String(), values[settings.OAuthIssuer], values[settings.OAuthClientID],
	}, "\x00")))
	authConfig := httpauth.Config{OAuth: oauth, Secure: r.origin.Scheme == "https",
		FlowVersion: hex.EncodeToString(fingerprint[:])}
	return &runtimeConfig{overrides: overrides, values: values, e2b: e2bTarget, ssh: sshTarget, auth: authConfig,
		allowAdminPrivate: allowAdminPrivate}, nil
}

func allowAdminPrivateEndpoints(values settings.Values) (bool, error) {
	value := strings.TrimSpace(values[settings.AllowAdminPrivateEndpoints])
	if value == "" {
		return false, nil
	}
	allowPrivate, err := strconv.ParseBool(value)
	if err != nil {
		return false, settings.Invalid("INVALID_SETTING_VALUE", "allow admin private endpoints must be a boolean")
	}
	return allowPrivate, nil
}

func oauthProvider(ctx context.Context, values settings.Values, origin *url.URL, allowPrivate bool) (httpauth.OAuthProvider, error) {
	issuer, id, secret := values[settings.OAuthIssuer], values[settings.OAuthClientID], values[settings.OAuthSecret]
	if issuer == "" && id == "" && secret == "" {
		return nil, nil
	}
	if issuer == "" || id == "" || secret == "" {
		return nil, settings.Invalid("MISSING_OAUTH_CONFIG", "OAuth requires an issuer, client ID, and client secret")
	}
	if err := auth.ValidateOIDCIssuer(issuer); err != nil {
		return nil, settings.Invalid("INVALID_OAUTH_ISSUER", err.Error())
	}
	discovery, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	callback := origin.String() + "/auth/oauth/callback"
	var provider *oidc.Provider
	var err error
	if allowPrivate {
		provider, err = oidc.NewAllowingPrivate(discovery, issuer, id, secret, callback)
	} else {
		provider, err = oidc.New(discovery, issuer, id, secret, callback)
	}
	if err != nil {
		return nil, settings.Invalid("OAUTH_DISCOVERY_FAILED", "could not discover the OAuth issuer")
	}
	return provider, nil
}

func sameSettings(a, b settings.Values, keys ...settings.Key) bool {
	for _, key := range keys {
		if a[key] != b[key] {
			return false
		}
	}
	return true
}

const settingsRefreshTTL = 5 * time.Second

func (r *instanceSettings) ensureFresh() *runtimeConfig {
	current := r.current.Load()
	now := time.Now()
	if now.Sub(time.Unix(0, r.checkedAt.Load())) < settingsRefreshTTL || !r.refreshing.CompareAndSwap(false, true) {
		return current
	}
	r.refreshMu.Lock()
	defer r.refreshMu.Unlock()
	if r.closed || now.Sub(time.Unix(0, r.checkedAt.Load())) < settingsRefreshTTL {
		r.refreshing.Store(false)
		return current
	}
	r.checkedAt.Store(now.UnixNano())
	r.refreshes.Go(func() {
		defer r.refreshing.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = r.reload(ctx, current)
	})
	return current
}

func (r *instanceSettings) stopRefresh() {
	r.refreshMu.Lock()
	r.closed = true
	r.refreshMu.Unlock()
	r.refreshes.Wait()
}

func (r *instanceSettings) Resolve(name string) run.Target {
	config := r.ensureFresh()
	switch name {
	case "":
		if config.e2b.Provider == nil && config.ssh.Provider != nil {
			return config.ssh
		}
		return config.e2b
	case sandbox.ProviderE2B:
		return config.e2b
	case sandbox.ProviderSSH:
		return config.ssh
	default:
		return run.Target{Name: name}
	}
}

func (r *instanceSettings) Mode() string { return r.Resolve("").Name }

func (r *instanceSettings) Host() string { return r.origin.Host }

func (r *instanceSettings) Auth() httpauth.Config { return r.ensureFresh().auth }

func (r *instanceSettings) AllowAdminPrivateEndpoints() bool {
	return r.ensureFresh().allowAdminPrivate
}

func (r *instanceSettings) Fields() []settings.Field {
	config := r.ensureFresh()
	return settings.Fields(config.values, config.overrides)
}

func (r *instanceSettings) Update(ctx context.Context, changes []settings.Change) ([]settings.Field, error) {
	current := r.current.Load()
	for {
		overrides, err := settings.Apply(current.overrides, changes)
		if err != nil {
			return nil, err
		}
		next, err := r.prepare(ctx, overrides, current)
		if err != nil {
			return nil, err
		}
		saved, err := r.repo.SaveSettingOverrides(ctx, current.revision, next.overrides)
		if err != nil {
			return nil, err
		}
		if saved {
			next.revision = current.revision + 1
			r.publish(next)
			return settings.Fields(next.values, next.overrides), nil
		}
		current, err = r.reload(ctx, current)
		if err != nil {
			return nil, err
		}
	}
}

func (r *instanceSettings) reload(ctx context.Context, previous *runtimeConfig) (*runtimeConfig, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if current := r.current.Load(); current.revision > previous.revision {
		return current, nil
	}
	// A writer may have committed before publishing, or committed through
	// another repository connection. Rebuild from the durable snapshot.
	stored, err := r.repo.SettingOverrides(ctx)
	if err != nil {
		return nil, err
	}
	if current := r.current.Load(); current.revision >= stored.Revision {
		return current, nil
	}
	current, err := r.prepare(ctx, stored.Values, previous)
	if err != nil {
		return nil, err
	}
	current.revision = stored.Revision
	return r.publish(current), nil
}

func (r *instanceSettings) publish(next *runtimeConfig) *runtimeConfig {
	for {
		current := r.current.Load()
		if current.revision >= next.revision {
			return current
		}
		if r.current.CompareAndSwap(current, next) {
			return next
		}
	}
}

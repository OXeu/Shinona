package main

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"

	"github.com/OXeu/shinona/internal/adapter/e2b"
	"github.com/OXeu/shinona/internal/adapter/httpauth"
	"github.com/OXeu/shinona/internal/adapter/notify"
	"github.com/OXeu/shinona/internal/adapter/oidc"
	"github.com/OXeu/shinona/internal/adapter/preview"
	"github.com/OXeu/shinona/internal/adapter/rest"
	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/adapter/sshsandbox"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/settings"
)

type environment map[string]string

func readEnvironment(path string) (environment, error) {
	values, err := godotenv.Read(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("could not read .env")
	}
	return values, nil
}

func (e environment) lookup(key string) (string, bool) {
	if value, ok := os.LookupEnv(key); ok {
		return value, true
	}
	value := e[key]
	return value, value != ""
}

func (e environment) value(key, fallback string) string {
	if value, ok := e.lookup(key); ok {
		return value
	}
	return fallback
}

func (e environment) boundedInt(key string, fallback, from, through int) (int, error) {
	raw := e.value(key, strconv.Itoa(fallback))
	value, err := strconv.Atoi(raw)
	if err != nil || value < from || value > through {
		return 0, fmt.Errorf("%s must be an integer between %d and %d", key, from, through)
	}
	return value, nil
}

func openDatabase(ctx context.Context, e environment) (*sqlstore.Database, error) {
	config := sqlstore.DefaultConfig()
	const readConnections = "SHINONA_SQLITE_READ_CONNECTIONS"
	if _, explicit := e.lookup(readConnections); explicit {
		connections, err := e.boundedInt(readConnections, 0, 1, sqlstore.MaxReadConnections)
		if err != nil {
			return nil, err
		}
		config.ReadConnections = connections
	}
	cacheBytes, err := cacheBudget(e, "SHINONA_SQLITE_TRANSCRIPT_CACHE_MIB", config.TranscriptCacheBytes)
	if err != nil {
		return nil, err
	}
	config.TranscriptCacheBytes = cacheBytes
	return sqlstore.OpenWithConfig(ctx, e.value("SHINONA_DATABASE", "shinona.db"), config)
}

func authLimits(e environment) (httpauth.Limits, error) {
	defaults := httpauth.DefaultLimits()
	entries, err := e.boundedInt("SHINONA_AUTH_RATE_LIMIT_ENTRIES", defaults.RateLimitEntries, 1, 262144)
	if err != nil {
		return httpauth.Limits{}, err
	}
	return httpauth.Limits{RateLimitEntries: entries}, nil
}

func apiConfig(e environment) (rest.Config, error) {
	config := rest.DefaultConfig()
	limits := &config.Transcript
	var err error
	limits.Exports, err = e.boundedInt("SHINONA_TRANSCRIPT_EXPORT_CONCURRENCY", limits.Exports, 1, 32)
	if err != nil {
		return rest.Config{}, err
	}
	limits.Pages, err = e.boundedInt("SHINONA_TRANSCRIPT_PAGE_CONCURRENCY", limits.Pages, 1, 128)
	if err != nil {
		return rest.Config{}, err
	}
	limits.ResponseCacheBytes, err = cacheBudget(e, "SHINONA_TRANSCRIPT_RESPONSE_CACHE_MIB", limits.ResponseCacheBytes)
	if err != nil {
		return rest.Config{}, err
	}
	limits.TurnCacheBytes, err = cacheBudget(e, "SHINONA_TRANSCRIPT_TURN_CACHE_MIB", limits.TurnCacheBytes)
	if err != nil {
		return rest.Config{}, err
	}
	config.SessionListCacheBytes, err = cacheBudget(e, "SHINONA_SESSION_LIST_CACHE_MIB", config.SessionListCacheBytes)
	if err != nil {
		return rest.Config{}, err
	}
	return config, nil
}

type previewSettings struct {
	origin        url.URL
	signingSecret []byte
	disableWS     bool
}

func configuredPreview(e environment) (previewSettings, error) {
	var config previewSettings
	if value := strings.TrimSpace(e.value("SHINONA_PREVIEW_ORIGIN", "")); value != "" {
		origin, err := preview.ParseOrigin(value)
		if err != nil {
			return config, fmt.Errorf("SHINONA_PREVIEW_ORIGIN: %w", err)
		}
		config.origin = *origin
	}
	if value := e.value("SHINONA_PREVIEW_SIGNING_SECRET", ""); value != "" {
		secret, err := hex.DecodeString(value)
		if err != nil {
			secret = []byte(value)
		}
		config.signingSecret = secret
	}
	if value := strings.TrimSpace(e.value("SHINONA_PREVIEW_DISABLE_WS", "")); value != "" {
		disableWS, err := strconv.ParseBool(value)
		if err != nil {
			return config, errors.New("SHINONA_PREVIEW_DISABLE_WS must be a boolean")
		}
		config.disableWS = disableWS
	}
	return config, nil
}

type pinAgentSettings struct {
	enableLongPoll  bool
	vapidPublicKey  string
	vapidPrivateKey string
	vapidSubject    string
}

func configuredPinAgents(e environment) (pinAgentSettings, error) {
	const publicEnv, privateEnv = "SHINONA_VAPID_PUBLIC_KEY", "SHINONA_VAPID_PRIVATE_KEY"
	longPoll, err := strconv.ParseBool(cmp.Or(strings.TrimSpace(e.value("SHINONA_CHATOPS_ENABLE_LONG_POLL", "")), "false"))
	if err != nil {
		return pinAgentSettings{}, errors.New("SHINONA_CHATOPS_ENABLE_LONG_POLL must be a boolean")
	}
	publicKey := strings.TrimSpace(e.value(publicEnv, ""))
	privateKey := strings.TrimSpace(e.value(privateEnv, ""))
	if (publicKey == "") != (privateKey == "") {
		return pinAgentSettings{}, fmt.Errorf("%s and %s must be set together", publicEnv, privateEnv)
	}
	if publicKey != "" {
		if err := notify.ValidateVAPIDKeys(publicKey, privateKey); err != nil {
			return pinAgentSettings{}, fmt.Errorf("%s and %s: %w", publicEnv, privateEnv, err)
		}
	}
	subject := cmp.Or(strings.TrimSpace(e.value("SHINONA_VAPID_SUBJECT", "")), "mailto:shinona@localhost")
	if !validVAPIDSubject(subject) {
		return pinAgentSettings{}, errors.New("SHINONA_VAPID_SUBJECT must be a mailto: or HTTPS URL")
	}
	return pinAgentSettings{
		enableLongPoll: longPoll, vapidPublicKey: publicKey, vapidPrivateKey: privateKey, vapidSubject: subject,
	}, nil
}

func validVAPIDSubject(subject string) bool {
	uri, err := url.Parse(subject)
	if err != nil {
		return false
	}
	switch uri.Scheme {
	case "mailto":
		address, err := mail.ParseAddress(uri.Opaque)
		return err == nil && address.Address == uri.Opaque
	case "https":
		return uri.Hostname() != "" && uri.User == nil
	default:
		return false
	}
}

func cacheBudget(e environment, key string, fallbackBytes int) (int, error) {
	const mib = 1 << 20
	value, err := e.boundedInt(key, fallbackBytes/mib, 0, 512)
	return value * mib, err
}

type stepSettings struct {
	leaseTTL time.Duration
	budget   time.Duration
}

func configuredSteps(e environment) (stepSettings, error) {
	settings := stepSettings{leaseTTL: 45 * time.Second}
	if value, ok := e.lookup("SHINONA_STEP_LEASE_TTL"); ok {
		ttl, err := time.ParseDuration(strings.TrimSpace(value))
		if err != nil || ttl <= 0 {
			return stepSettings{}, errors.New("SHINONA_STEP_LEASE_TTL must be a positive duration")
		}
		settings.leaseTTL = ttl
	}
	if value, ok := e.lookup("SHINONA_STEP_BUDGET"); ok {
		budget, err := time.ParseDuration(strings.TrimSpace(value))
		if err != nil || budget < 0 {
			return stepSettings{}, errors.New("SHINONA_STEP_BUDGET must be a nonnegative duration")
		}
		settings.budget = budget
	}
	return settings, nil
}

func workspaceTimeouts(e environment) (run.WorkspaceTimeouts, error) {
	limits := run.DefaultWorkspaceTimeouts()
	for _, option := range []struct {
		key     string
		timeout *time.Duration
		maximum int
	}{
		{"SHINONA_WORKSPACE_OPERATION_TIMEOUT_SECONDS", &limits.Operation, 600},
		{"SHINONA_PROJECT_SANDBOX_TIMEOUT_SECONDS", &limits.Lifecycle, 900},
		{"SHINONA_WORKSPACE_CLEANUP_TIMEOUT_SECONDS", &limits.Cleanup, 60},
	} {
		seconds, err := e.boundedInt(option.key, int(*option.timeout/time.Second), 1, option.maximum)
		if err != nil {
			return run.WorkspaceTimeouts{}, err
		}
		*option.timeout = time.Duration(seconds) * time.Second
	}
	return limits, nil
}

func trustedProxyNetworks(raw string) ([]netip.Prefix, error) {
	var networks []netip.Prefix
	for entry := range strings.FieldsSeq(strings.ReplaceAll(raw, ",", " ")) {
		prefix, err := netip.ParsePrefix(entry)
		if err != nil {
			return nil, errors.New("SHINONA_TRUSTED_PROXIES must list CIDR networks")
		}
		networks = append(networks, prefix.Masked())
	}
	return networks, nil
}

func e2bSandboxProvider(values settings.Values, defaults run.ProjectSandboxConfig, client *http.Client,
	store e2b.WorkspaceStore, cleanup time.Duration, leases *e2b.ProjectLeases,
) (sandbox.Provider, error) {
	key := values[settings.E2BAPIKey]
	if key == "" {
		return nil, nil
	}
	boxes, err := e2b.New(e2b.Config{
		APIKey: key, Template: defaults.Template, BaseURL: values[settings.E2BBaseURL],
		ProxyURL: values[settings.E2BProxyURL], Domain: values[settings.E2BDomain],
		Timeout: time.Duration(defaults.TimeoutSeconds) * time.Second, OnTimeout: defaults.OnTimeout,
		APIVersion: values[settings.E2BAPIVersion], WorkspaceUser: values[settings.E2BWorkspaceUser],
		WorkDirectory: values[settings.E2BWorkDirectory], CleanupTimeout: cleanup, ProjectLeases: leases,
	}, client, store)
	if err != nil {
		return nil, settings.Invalid("INVALID_E2B_CONFIG", err.Error())
	}
	return boxes, nil
}

func e2bSandboxDefaults(values settings.Values) (run.ProjectSandboxConfig, error) {
	config := run.ProjectSandboxConfig{
		Template:       cmp.Or(values[settings.E2BTemplate], settings.DefaultE2BTemplate),
		TimeoutSeconds: settings.DefaultE2BTimeoutSeconds,
		OnTimeout:      sandbox.TimeoutPause,
	}
	if value := values[settings.E2BTimeout]; value != "" {
		seconds, err := strconv.Atoi(value)
		if err != nil || seconds < 1 || seconds > sandbox.MaxTimeoutSeconds {
			return config, settings.Invalid("INVALID_E2B_TIMEOUT", "enter an E2B timeout between 1 and 86400 seconds")
		}
		config.TimeoutSeconds = seconds
	}
	if value := values[settings.E2BOnTimeout]; value != "" {
		if value != sandbox.TimeoutPause && value != sandbox.TimeoutKill {
			return config, settings.Invalid("INVALID_E2B_TIMEOUT", "the E2B timeout action must be pause or kill")
		}
		config.OnTimeout = value
	}
	return config, nil
}

func sshContainerConfig(e environment) (sshsandbox.ContainerConfig, error) {
	config := sshsandbox.DefaultContainerConfig()
	for _, option := range []struct {
		key     string
		value   *int
		minimum int
		limit   int
	}{
		{"SHINONA_SSH_CONTAINER_UID", &config.UID, 0, 1<<31 - 1},
		{"SHINONA_SSH_CONTAINER_GID", &config.GID, 0, 1<<31 - 1},
		{"SHINONA_SSH_CONTAINER_CPUS", &config.CPUs, 1, 1024},
		{"SHINONA_SSH_CONTAINER_MEMORY_MIB", &config.MemoryMiB, 1, 1 << 20},
		{"SHINONA_SSH_CONTAINER_PIDS", &config.Pids, 1, 1 << 20},
	} {
		value, err := e.boundedInt(option.key, *option.value, option.minimum, option.limit)
		if err != nil {
			return config, err
		}
		*option.value = value
	}
	config.WorkDirectory = e.value("SHINONA_SSH_CONTAINER_WORKDIR", config.WorkDirectory)
	return config, config.Validate()
}

func (r *sshRuntime) sshSandboxProvider(values settings.Values) (sandbox.Provider, error) {
	if values[settings.SSHAddress] == "" {
		return nil, nil
	}
	provider, err := sshsandbox.New(sshsandbox.Config{
		Address: values[settings.SSHAddress], User: values[settings.SSHUser],
		KeyPath: values[settings.SSHKeyPath], HostFingerprint: values[settings.SSHHostFingerprint],
		Template:  values[settings.SSHTemplate],
		Container: r.container, CleanupTimeout: r.cleanup, ProjectConnections: &r.instanceConnections,
	})
	if err != nil {
		return nil, settings.Invalid("INVALID_SSH_CONFIG", err.Error())
	}
	return provider, nil
}

func webOrigin(value string) (*url.URL, error) {
	return parseOrigin(value, "SHINONA_WEB_ORIGIN")
}

func parseOrigin(value, variable string) (*url.URL, error) {
	const requirement = "must be an HTTPS origin or an HTTP origin on loopback or a private IP address"
	origin, err := url.Parse(value)
	if err != nil || origin.Hostname() == "" || origin.User != nil || origin.Path != "" ||
		origin.RawQuery != "" || origin.Fragment != "" || origin.ForceQuery {
		return nil, fmt.Errorf("%s %s", variable, requirement)
	}
	host := origin.Hostname()
	local := isLoopback(host) || net.ParseIP(host).IsPrivate()
	if origin.Scheme != "https" && (origin.Scheme != "http" || !local) {
		return nil, fmt.Errorf("%s %s", variable, requirement)
	}
	return origin, nil
}

func oauthProvider(ctx context.Context, values settings.Values, origin *url.URL) (httpauth.OAuthProvider, error) {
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
	provider, err := oidc.New(discovery, issuer, id, secret, origin.String()+"/auth/oauth/callback")
	if err != nil {
		return nil, settings.Invalid("OAUTH_DISCOVERY_FAILED", "could not discover the OAuth issuer")
	}
	return provider, nil
}

func listenAddress(environment environment) (string, error) {
	address := environment.value("SHINONA_ADDR", "127.0.0.1:8780")
	if _, port, err := net.SplitHostPort(address); err != nil {
		return "", fmt.Errorf("SHINONA_ADDR: %w", err)
	} else if port == "" {
		return "", errors.New("SHINONA_ADDR must name a port")
	}
	return address, nil
}

func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || ip.IsLoopback()
}

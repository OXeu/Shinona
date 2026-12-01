package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
	"github.com/OXeu/shinona/internal/adapter/sshsandbox"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/keylock"
	"github.com/OXeu/shinona/internal/responsecache"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/settings"
)

const sshProviderCacheSize = 128

type personalSSHKey struct{ owner, server string }

type cachedSSHProvider struct {
	version  [sha256.Size]byte
	provider *sshsandbox.Provider
}

type sshRuntime struct {
	repo      settings.SSHRepository
	trusted   map[string]bool
	container sshsandbox.ContainerConfig
	cleanup   time.Duration
	providers *responsecache.Cache[personalSSHKey, cachedSSHProvider]
	owners    keylock.Locks[string]

	// The instance provider can dial private networks directly. A matching
	// personal provider must still go through its own dialing policy.
	instanceConnections sshsandbox.ProjectConnections
	personalConnections sshsandbox.ProjectConnections
}

func newSSHRuntime(repo settings.SSHRepository, env environment, cleanup time.Duration) (*sshRuntime, error) {
	trusted, err := trustedSSHAddresses(env.value("SHINONA_TRUSTED_SSH_ADDRESSES", ""))
	if err != nil {
		return nil, err
	}
	container, err := sshContainerConfig(env)
	if err != nil {
		return nil, err
	}
	return &sshRuntime{
		repo: repo, trusted: trusted, container: container, cleanup: cleanup,
		providers: responsecache.New[personalSSHKey, cachedSSHProvider](sshProviderCacheSize, sshProviderCacheSize),
	}, nil
}

func (r *sshRuntime) Close() error {
	return errors.Join(r.instanceConnections.Close(), r.personalConnections.Close())
}

func (r *sshRuntime) resolvePersonalSSH(owner string, server settings.SSHServer) (*sshsandbox.Provider, error) {
	key := personalSSHKey{owner, server.ID}
	config, err := json.Marshal(server.SSHServerInfo)
	if err != nil {
		return nil, err
	}
	keyHash := sha256.Sum256([]byte(server.PrivateKey))
	version := sha256.Sum256(append(config, keyHash[:]...))
	if cached, ok := r.providers.Get(key); ok && cached.version == version {
		return cached.provider, nil
	}
	provider, err := r.personalSSH(server)
	if err != nil {
		return nil, err
	}
	r.providers.Put(key, cachedSSHProvider{version, provider}, 1)
	return provider, nil
}

func canonicalSSHAddress(raw string) (string, error) {
	host, port, err := net.SplitHostPort(raw)
	host = strings.TrimRight(host, ".")
	number, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || number < 1 || number > 65535 || host == "" ||
		strings.ContainsAny(host, " /?#@%\r\n\t") {
		return "", errors.New("SSH address must be a host and port")
	}
	return net.JoinHostPort(strings.ToLower(host), strconv.Itoa(number)), nil
}

func trustedSSHAddresses(raw string) (map[string]bool, error) {
	trusted := make(map[string]bool)
	for _, entry := range strings.Fields(strings.ReplaceAll(raw, ",", " ")) {
		address, err := canonicalSSHAddress(entry)
		if err != nil {
			return nil, errors.New("SHINONA_TRUSTED_SSH_ADDRESSES must list host:port addresses")
		}
		trusted[address] = true
	}
	return trusted, nil
}

func (r *sshRuntime) personalSSH(server settings.SSHServer) (*sshsandbox.Provider, error) {
	config := sshsandbox.Config{
		Address: server.Address, User: server.User, HostFingerprint: server.HostFingerprint,
		Template: server.Template, PrivateKey: server.PrivateKey,
		Container:          r.container,
		CleanupTimeout:     r.cleanup,
		ProjectConnections: &r.personalConnections,
	}
	if !r.trusted[server.Address] {
		host, _, err := net.SplitHostPort(server.Address)
		if err != nil {
			return nil, sshAddressError()
		}
		if err := httpclient.CheckHost(host); err != nil {
			if errors.Is(err, httpclient.ErrPrivateEndpoint) {
				return nil, sshPrivateAddressError()
			}
			return nil, sshAddressError()
		}
		config.DialContext = httpclient.DialPublic
	}
	provider, err := sshsandbox.New(config)
	switch {
	case errors.Is(err, sshsandbox.ErrInvalidFingerprint):
		return nil, settings.Invalid("SSH_INVALID_FINGERPRINT", err.Error())
	case errors.Is(err, sshsandbox.ErrInvalidPrivateKey):
		return nil, settings.Invalid("SSH_INVALID_PRIVATE_KEY", err.Error())
	case errors.Is(err, sshsandbox.ErrEncryptedKey):
		return nil, settings.Invalid("SSH_ENCRYPTED_KEY", err.Error())
	case err != nil:
		return nil, settings.Invalid("INVALID_PERSONAL_SSH", err.Error())
	}
	return provider, nil
}

func (r *runtime) ResolveForAccount(ctx context.Context, owner, name string) (run.Target, error) {
	return r.resolveAccountTarget(ctx, owner, name, nil)
}

func (r *runtime) ResolveForAdmission(ctx context.Context, owner, name string, hasPersonalSSH bool) (run.Target, error) {
	return r.resolveAccountTarget(ctx, owner, name, &hasPersonalSSH)
}

func (r *runtime) resolveAccountTarget(ctx context.Context, owner, name string, hasPersonalSSH *bool) (run.Target, error) {
	target := r.Resolve(name)
	id, personal := settings.SSHProviderServerID(name)
	if !personal && (name != "" || target.Provider != nil || hasPersonalSSH != nil && !*hasPersonalSSH) {
		return target, nil
	}
	// Keep the settings read and cache fill in the same critical section.
	release, err := r.sshRuntime.owners.Acquire(ctx, owner, false)
	if err != nil {
		return target, err
	}
	defer release()
	var server settings.SSHServer
	if personal {
		server, err = r.sshRuntime.repo.SSHServer(ctx, owner, id)
	} else {
		server, err = r.sshRuntime.repo.DefaultSSHServer(ctx, owner)
	}
	if errors.Is(err, settings.ErrSSHServer) {
		if personal {
			r.providers.Delete(personalSSHKey{owner, id})
		}
		return target, nil
	}
	if err != nil {
		return target, err
	}
	target = sshTarget(server.SSHServerInfo)
	target.ResolveAgent = r.resolveAgent
	target.ValidateAgent = r.modelRuntime.validateAgent
	provider, err := r.resolvePersonalSSH(owner, server)
	if err != nil {
		return target, err
	}
	target.Provider = provider
	return target, nil
}

func (r *runtime) ResolveSandboxPolicies(ctx context.Context, owner string, hasPersonalSSH *bool) ([]sandbox.Policy, error) {
	target := r.Resolve("")
	if target.Provider != nil {
		return target.Policies(owner), nil
	}
	if hasPersonalSSH == nil {
		exists, err := r.sshRuntime.repo.HasSSHServer(ctx, owner)
		if err != nil {
			return nil, err
		}
		hasPersonalSSH = &exists
	}
	if *hasPersonalSSH {
		return []sandbox.Policy{sandbox.Shared}, nil
	}
	return nil, nil
}

func (r *runtime) ProjectTargets(ctx context.Context, owner string) ([]run.Target, error) {
	targets := make([]run.Target, 0, 2)
	config := r.ensureFresh()
	for _, target := range []run.Target{config.e2b, config.ssh} {
		if _, ok := target.Provider.(sandbox.ManagedProjectProvider); ok {
			targets = append(targets, target)
		}
	}
	servers, err := r.sshRuntime.repo.SSHServers(ctx, owner)
	if err != nil {
		return nil, err
	}
	for _, server := range servers {
		targets = append(targets, sshTarget(server))
	}
	return targets, nil
}

func sshTarget(server settings.SSHServerInfo) run.Target {
	return run.Target{Name: settings.SSHProviderName(server.ID), Label: server.Name,
		Defaults: run.ProjectSandboxConfig{Template: server.Template}}
}

func (r *sshRuntime) SSHServers(ctx context.Context) ([]settings.SSHServerInfo, error) {
	return r.repo.SSHServers(ctx, auth.CurrentUser(ctx).ID)
}

func (r *sshRuntime) sshConnectionSettings(ctx context.Context, owner string, server settings.SSHServer) (settings.SSHServer, error) {
	server.User = strings.TrimSpace(server.User)
	server.Template = strings.TrimSpace(server.Template)
	server.HostFingerprint = strings.TrimSpace(server.HostFingerprint)
	server.PrivateKey = strings.TrimSpace(server.PrivateKey)
	if server.Template == "" {
		server.Template = settings.DefaultSSHImage
	}
	if server.User == "" || len(server.User) > 255 || strings.ContainsAny(server.User, "\x00\r\n") {
		return settings.SSHServer{}, settings.Invalid("SSH_INVALID_USER", "enter a valid SSH user")
	}
	server.Address = strings.TrimSpace(server.Address)
	if len(server.Address) > 255 {
		return settings.SSHServer{}, sshAddressError()
	}
	address, err := canonicalSSHAddress(server.Address)
	if err != nil {
		return settings.SSHServer{}, sshAddressError()
	}
	server.Address = address
	if server.ID == "" {
		return server, nil
	}
	previous, err := r.repo.SSHServer(ctx, owner, server.ID)
	if err != nil {
		return settings.SSHServer{}, err
	}
	if server.PrivateKey == "" {
		previousAddress, err := canonicalSSHAddress(strings.TrimSpace(previous.Address))
		if err != nil || address != previousAddress {
			return settings.SSHServer{}, settings.Invalid("SSH_INVALID_PRIVATE_KEY", "enter a private key for the changed SSH address")
		}
		server.PrivateKey = previous.PrivateKey
	}
	return server, nil
}

func (r *sshRuntime) SaveSSHServer(ctx context.Context, server settings.SSHServer) (settings.SSHServerInfo, error) {
	owner := auth.CurrentUser(ctx).ID
	release, err := r.owners.Acquire(ctx, owner, false)
	if err != nil {
		return settings.SSHServerInfo{}, err
	}
	defer release()
	keepKey := server.ID != "" && strings.TrimSpace(server.PrivateKey) == ""
	server, err = r.sshConnectionSettings(ctx, owner, server)
	if err != nil {
		return settings.SSHServerInfo{}, err
	}
	server.Name = strings.Join(strings.Fields(server.Name), " ")
	if server.Name == "" || len(server.Name) > 160 || !run.ValidTemplateName(server.Template) {
		return settings.SSHServerInfo{}, settings.Invalid("INVALID_PERSONAL_SSH", "enter a server name and a valid Docker image")
	}
	create := server.ID == ""
	if create {
		server.ID = uuid.NewString()
	}
	if _, err := r.personalSSH(server); err != nil {
		return settings.SSHServerInfo{}, err
	}
	if keepKey {
		// The saved key is used for validation only. Preserve any key
		// rotation committed by another runtime after the settings read.
		server.PrivateKey = ""
	}
	if err := r.repo.SaveSSHServer(ctx, owner, server, create); err != nil {
		return settings.SSHServerInfo{}, err
	}
	r.providers.Delete(personalSSHKey{owner, server.ID})
	return server.SSHServerInfo, nil
}

func (r *sshRuntime) TestSSHServer(ctx context.Context, server settings.SSHServer) error {
	// The connection test uses only the SSH fields, including the saved key when omitted.
	server.Template = settings.DefaultSSHImage
	server, err := r.sshConnectionSettings(ctx, auth.CurrentUser(ctx).ID, server)
	if err != nil {
		return err
	}
	provider, err := r.personalSSH(server)
	if err != nil {
		return err
	}
	return sshTestError(provider.TestConnection(ctx))
}

func sshAddressError() error {
	return settings.Invalid("SSH_INVALID_ADDRESS", "SSH address must be a host and port")
}

func sshPrivateAddressError() error {
	return settings.Invalid("SSH_PRIVATE_ADDRESS", "the SSH address is private and has not been allowed by the operator")
}

func sshTestError(err error) error {
	if err == nil {
		return nil
	}
	network, _ := errors.AsType[net.Error](err)
	timedOut := errors.Is(err, context.DeadlineExceeded) || network != nil && network.Timeout()
	var dns *net.DNSError
	var algorithms *ssh.AlgorithmNegotiationError
	switch {
	case errors.Is(err, sshsandbox.ErrDockerUnavailable) && timedOut:
		return settings.Invalid("SSH_DOCKER_TIMEOUT", "SSH connected, but the Docker check timed out")
	case errors.Is(err, sshsandbox.ErrDockerUnavailable):
		return settings.Invalid("SSH_DOCKER_UNAVAILABLE", "SSH connected, but Docker is unavailable to the SSH user")
	case errors.Is(err, sshsandbox.ErrHostKeyMismatch):
		return settings.Invalid("SSH_HOST_KEY_MISMATCH", sshsandbox.ErrHostKeyMismatch.Error())
	case errors.Is(err, sshsandbox.ErrAuthentication):
		return settings.Invalid("SSH_AUTHENTICATION_FAILED", sshsandbox.ErrAuthentication.Error())
	case errors.Is(err, httpclient.ErrPrivateEndpoint):
		return sshPrivateAddressError()
	case errors.As(err, &dns) && !timedOut:
		return settings.Invalid("SSH_DNS_FAILED", "could not resolve the SSH hostname")
	case timedOut:
		return settings.Invalid("SSH_CONNECTION_TIMEOUT", "the SSH connection timed out")
	case errors.As(err, &algorithms):
		return settings.Invalid("SSH_ALGORITHM_MISMATCH", "the SSH client and server have no compatible algorithms")
	case errors.Is(err, sshsandbox.ErrHandshake):
		return settings.Invalid("SSH_HANDSHAKE_FAILED", "the server accepted TCP but the SSH handshake failed")
	case errors.Is(err, syscall.ECONNREFUSED):
		return settings.Invalid("SSH_CONNECTION_REFUSED", "the SSH port refused the connection")
	case errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH):
		return settings.Invalid("SSH_HOST_UNREACHABLE", "the SSH host is unreachable from the application server")
	default:
		return settings.Invalid("SSH_CONNECTION_FAILED", "could not open a TCP connection to the SSH host")
	}
}

func (r *sshRuntime) RemoveSSHServer(ctx context.Context, id string) error {
	owner := auth.CurrentUser(ctx).ID
	release, err := r.owners.Acquire(ctx, owner, false)
	if err != nil {
		return err
	}
	defer release()
	if err := r.repo.RemoveSSHServer(ctx, owner, id); err != nil {
		return err
	}
	r.providers.Delete(personalSSHKey{owner, id})
	return nil
}

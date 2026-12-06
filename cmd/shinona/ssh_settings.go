package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"syscall"
	"time"
	"uuid"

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
	version      [sha256.Size]byte
	allowPrivate bool
	provider     *sshsandbox.Provider
}

type sshRuntime struct {
	repo         settings.SSHRepository
	trusted      map[string]bool
	container    sshsandbox.ContainerConfig
	cleanup      time.Duration
	providers    *responsecache.Cache[personalSSHKey, cachedSSHProvider]
	owners       keylock.Locks[string]
	allowPrivate func(context.Context, string) bool

	// Isolate connections by dial policy, and keep instance and personal
	// providers in separate pools.
	instanceConnections        sshsandbox.ProjectConnections
	personalConnections        sshsandbox.ProjectConnections
	personalPrivateConnections sshsandbox.ProjectConnections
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
	return errors.Join(r.instanceConnections.Close(), r.personalConnections.Close(), r.personalPrivateConnections.Close())
}

func (r *sshRuntime) allowsPrivate(ctx context.Context, owner string) bool {
	return owner != "" && r.allowPrivate != nil && r.allowPrivate(ctx, owner)
}

func (r *sshRuntime) resolvePersonalSSH(ctx context.Context, owner string, server settings.SSHServer) (*sshsandbox.Provider, error) {
	allowPrivate := r.allowsPrivate(ctx, owner)
	key := personalSSHKey{owner, server.ID}
	config, err := json.Marshal(server.SSHServerInfo)
	if err != nil {
		return nil, err
	}
	keyHash := sha256.Sum256([]byte(server.PrivateKey))
	version := sha256.Sum256(append(config, keyHash[:]...))
	if cached, ok := r.providers.Get(key); ok && cached.version == version && cached.allowPrivate == allowPrivate {
		return cached.provider, nil
	}
	provider, err := r.personalSSH(server, allowPrivate)
	if err != nil {
		return nil, err
	}
	r.providers.Put(key, cachedSSHProvider{version: version, allowPrivate: allowPrivate, provider: provider}, 1)
	return provider, nil
}

func trustedSSHAddresses(raw string) (map[string]bool, error) {
	trusted := make(map[string]bool)
	for entry := range strings.FieldsSeq(strings.ReplaceAll(raw, ",", " ")) {
		address, err := settings.CanonicalSSHAddress(entry)
		if err != nil {
			return nil, errors.New("SHINONA_TRUSTED_SSH_ADDRESSES must list host:port addresses")
		}
		trusted[address] = true
	}
	return trusted, nil
}

func (r *sshRuntime) personalSSH(server settings.SSHServer, allowPrivate bool) (*sshsandbox.Provider, error) {
	config := sshsandbox.Config{
		Address: server.Address, User: server.User, HostFingerprint: server.HostFingerprint,
		Template: server.Template, PrivateKey: server.PrivateKey,
		Container:      r.container,
		CleanupTimeout: r.cleanup,
	}
	if r.trusted[server.Address] || allowPrivate {
		config.ProjectConnections = &r.personalPrivateConnections
	} else {
		config.ProjectConnections = &r.personalConnections
		if err := checkPersonalSSHHost(server.Address); err != nil {
			return nil, err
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

func checkPersonalSSHHost(address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return sshAddressError()
	}
	err = httpclient.CheckHost(host)
	switch {
	case errors.Is(err, httpclient.ErrPrivateEndpoint):
		return sshPrivateAddressError()
	case err != nil:
		return sshAddressError()
	default:
		return nil
	}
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
	provider, err := r.resolvePersonalSSH(ctx, owner, server)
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
	server.Template = cmp.Or(strings.TrimSpace(server.Template), settings.DefaultSSHImage)
	server.HostFingerprint = strings.TrimSpace(server.HostFingerprint)
	server.PrivateKey = strings.TrimSpace(server.PrivateKey)
	if server.User == "" || len(server.User) > 255 || strings.ContainsAny(server.User, "\x00\r\n") {
		return settings.SSHServer{}, settings.Invalid("SSH_INVALID_USER", "enter a valid SSH user")
	}
	server.Address = strings.TrimSpace(server.Address)
	if len(server.Address) > 255 {
		return settings.SSHServer{}, sshAddressError()
	}
	address, err := settings.CanonicalSSHAddress(server.Address)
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
		previousAddress, err := settings.CanonicalSSHAddress(previous.Address)
		if err != nil || address != previousAddress {
			return settings.SSHServer{}, sshKeyRequiredError()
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
		server.ID = uuid.New().String()
	}
	if _, err := r.personalSSH(server, r.allowsPrivate(ctx, owner)); err != nil {
		return settings.SSHServerInfo{}, err
	}
	if keepKey {
		// The saved key is used for validation only. Preserve any key
		// rotation at the same address committed after the settings read.
		server.PrivateKey = ""
	}
	err = r.repo.SaveSSHServer(ctx, owner, server, create)
	if errors.Is(err, settings.ErrSSHKeyRequired) {
		return settings.SSHServerInfo{}, sshKeyRequiredError()
	}
	if err != nil {
		return settings.SSHServerInfo{}, err
	}
	r.providers.Delete(personalSSHKey{owner, server.ID})
	return server.SSHServerInfo, nil
}

func (r *sshRuntime) TestSSHServer(ctx context.Context, server settings.SSHServer) error {
	// The connection test uses only the SSH fields, including the saved key when omitted.
	server.Template = settings.DefaultSSHImage
	owner := auth.CurrentUser(ctx).ID
	server, err := r.sshConnectionSettings(ctx, owner, server)
	if err != nil {
		return err
	}
	provider, err := r.personalSSH(server, r.allowsPrivate(ctx, owner))
	if err != nil {
		return err
	}
	return sshTestError(provider.TestConnection(ctx))
}

func sshAddressError() error {
	return settings.Invalid("SSH_INVALID_ADDRESS", "SSH address must be a host and port")
}

func sshKeyRequiredError() error {
	return settings.Invalid("SSH_INVALID_PRIVATE_KEY", settings.ErrSSHKeyRequired.Error())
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
	}
	if _, ok := errors.AsType[*net.DNSError](err); ok && !timedOut {
		return settings.Invalid("SSH_DNS_FAILED", "could not resolve the SSH hostname")
	}
	if timedOut {
		return settings.Invalid("SSH_CONNECTION_TIMEOUT", "the SSH connection timed out")
	}
	if _, ok := errors.AsType[*ssh.AlgorithmNegotiationError](err); ok {
		return settings.Invalid("SSH_ALGORITHM_MISMATCH", "the SSH client and server have no compatible algorithms")
	}
	switch {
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

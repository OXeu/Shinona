package sshsandbox

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/OXeu/shinona/internal/keylock"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/timing"
)

const (
	connectTimeout            = 10 * time.Second
	projectIdleTimeout        = 30 * time.Second
	projectConnectionAge      = 5 * time.Minute
	maxIdleProjectConnections = 64
	maxIdleConnectionsPerKey  = 4
)

// ProjectConnections shares idle SSH transports and provisioning state.
// Each transport belongs to one lease at a time. The zero value is ready to use.
type ProjectConnections struct {
	gates  keylock.Locks[provisionKey]
	limits legacyLimitTracker
	mu     sync.Mutex
	idle   map[projectConnectionKey][]*idleProjectConnection
	count  int
	closed bool
}

type provisionKey struct {
	address         string
	hostFingerprint string
	project         sandbox.ProjectKey
}

func (p *Provider) connectionKey(spec sandbox.Spec) projectConnectionKey {
	return projectConnectionKey{owner: spec.OwnerID, identity: p.identity}
}

func (p *Provider) lockProject(ctx context.Context, spec sandbox.Spec) (func(), error) {
	// The Docker container belongs to the project on this host across SSH credential changes.
	key := provisionKey{address: p.identity.address, hostFingerprint: p.identity.hostFingerprint, project: spec.ProjectKey()}
	return p.projects.gates.Acquire(ctx, key, false)
}

type projectConnectionKey struct {
	owner    string
	identity connectionIdentity
}

type connectionIdentity struct {
	address, user, hostFingerprint, keyFingerprint string
}

type projectConnection struct {
	client *ssh.Client
	opened time.Time
}

type idleProjectConnection struct {
	conn  *projectConnection
	timer *time.Timer
}

func (p *ProjectConnections) take(key projectConnectionKey) *projectConnection {
	for {
		p.mu.Lock()
		entries := p.idle[key]
		if len(entries) == 0 {
			p.mu.Unlock()
			return nil
		}
		last := len(entries) - 1
		entry := entries[last]
		p.removeIdle(key, entries, last)
		p.mu.Unlock()
		if entry.timer.Stop() {
			return entry.conn
		}
		_ = entry.conn.client.Close()
	}
}

func (p *ProjectConnections) removeIdle(key projectConnectionKey, entries []*idleProjectConnection, index int) {
	if len(entries) == 1 {
		delete(p.idle, key)
	} else {
		p.idle[key] = slices.Delete(entries, index, index+1)
	}
	p.count--
}

func (p *ProjectConnections) put(key projectConnectionKey, conn *projectConnection) error {
	lifetime := min(projectIdleTimeout, projectConnectionAge-time.Since(conn.opened))
	p.mu.Lock()
	if p.closed || lifetime <= 0 || p.count >= maxIdleProjectConnections || len(p.idle[key]) >= maxIdleConnectionsPerKey {
		p.mu.Unlock()
		return conn.client.Close()
	}
	if p.idle == nil {
		p.idle = make(map[projectConnectionKey][]*idleProjectConnection)
	}
	entry := &idleProjectConnection{conn: conn}
	entry.timer = time.AfterFunc(lifetime, func() {
		p.mu.Lock()
		entries := p.idle[key]
		index := slices.Index(entries, entry)
		if index < 0 {
			p.mu.Unlock()
			return
		}
		p.removeIdle(key, entries, index)
		p.mu.Unlock()
		_ = conn.client.Close()
	})
	p.idle[key] = append(p.idle[key], entry)
	p.count++
	p.mu.Unlock()
	return nil
}

// Close releases idle transports and closes outstanding transports when their
// leases are returned.
func (p *ProjectConnections) Close() error {
	p.mu.Lock()
	p.closed = true
	idle := p.idle
	p.idle = nil
	p.count = 0
	p.mu.Unlock()
	var err error
	for _, entries := range idle {
		for _, entry := range entries {
			entry.timer.Stop()
			err = errors.Join(err, entry.conn.client.Close())
		}
	}
	return err
}

func (p *Provider) connect(ctx context.Context, spec sandbox.Spec) (*workspace, error) {
	client, err := p.connectClient(ctx)
	if err != nil {
		return nil, err
	}
	return p.newWorkspace(client, spec), nil
}

func (p *Provider) newWorkspace(client *ssh.Client, spec sandbox.Spec) *workspace {
	return &workspace{client: client, name: fmt.Sprintf("shinona-%x", projectHash(spec)), cleanup: p.cleanup}
}

func (p *Provider) connectClient(ctx context.Context) (*ssh.Client, error) {
	defer timing.Start(ctx, "ssh_connect")()
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	dialed := timing.Start(ctx, "ssh_dial")
	conn, err := p.dial(ctx, "tcp", p.address)
	dialed()
	if err != nil {
		return nil, fmt.Errorf("dial the sandbox SSH host: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	handshake := timing.Start(ctx, "ssh_handshake")
	client, channels, requests, err := ssh.NewClientConn(conn, p.address, p.client)
	handshake()
	if !stop() || err != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %w", ErrHandshake, err)
	}
	return ssh.NewClient(client, channels, requests), nil
}

// TestConnection checks SSH authentication and Docker access without changing the host.
func (p *Provider) TestConnection(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	probe := *p
	client := *p.client
	client.AuthCallback = func(attempt *ssh.ClientAuthContext) (ssh.AuthMethod, error) {
		if len(attempt.AllowedMethods) > 0 && (!slices.Contains(attempt.AllowedMethods, "publickey") ||
			slices.Contains(attempt.TriedMethods, "publickey")) {
			return nil, ErrAuthentication
		}
		return nil, nil
	}
	probe.client = &client
	ws, err := probe.connect(ctx, sandbox.Spec{})
	if err != nil {
		return err
	}
	defer func() { _ = ws.Close(ctx) }()
	stop := context.AfterFunc(ctx, func() { _ = ws.Close(ctx) })
	defer stop()
	if err := ws.docker(ctx, "info", "--format", "{{.ServerVersion}}\n"); err != nil {
		return errors.Join(ErrDockerUnavailable, ctx.Err(), err)
	}
	return nil
}

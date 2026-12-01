package e2b

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	sdk "github.com/eric642/e2b-go-sdk"

	"github.com/OXeu/shinona/internal/keylock"
	"github.com/OXeu/shinona/internal/sandbox"
)

const renewEvery = time.Minute

type projectWorkspace struct {
	sandbox.Workspace
	box          *sdk.Sandbox
	refresh      func(context.Context, time.Duration) error
	releaseLease func(context.Context) error
}

func (w *projectWorkspace) failedTransport() bool {
	return w.Workspace.(*workspace).failedTransport()
}

func (w *projectWorkspace) ExecDurable(
	ctx context.Context, key string, command sandbox.Command, opts sandbox.DurableExecOptions,
) (sandbox.Result, error) {
	// ProjectLeases renews the sandbox for the lifetime of an active workspace.
	return w.Workspace.(sandbox.DurableExecWorkspace).ExecDurable(ctx, key, command, opts)
}

var _ sandbox.DurableExecWorkspace = (*projectWorkspace)(nil)

// ProjectLeases shares API discovery, provisioning, warm handles, and active renewals across provider
// versions. Its zero value is ready to use.
type ProjectLeases struct {
	gates       keylock.Locks[leaseKey]
	mu          sync.Mutex
	active      map[leaseKey]*projectLease
	warm        map[leaseKey]warmSandbox
	apiVersions map[string]*atomic.Int32
}

func (p *ProjectLeases) apiVersion(endpoint string) *atomic.Int32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.apiVersions == nil {
		p.apiVersions = make(map[string]*atomic.Int32)
	}
	version := p.apiVersions[endpoint]
	if version == nil {
		version = new(atomic.Int32)
		p.apiVersions[endpoint] = version
	}
	return version
}

type leaseKey struct {
	endpoint string
	project  sandbox.ProjectKey
}

type projectLease struct {
	box     *sdk.Sandbox
	users   int
	window  time.Duration
	refresh func(context.Context, time.Duration) error
	changed chan struct{}
	stop    context.CancelFunc
	done    chan struct{}
}

type warmSandbox struct {
	id        string
	box       *sdk.Sandbox
	timeout   time.Duration
	expiresAt time.Time
}

func warmWindow(timeout time.Duration) time.Duration {
	return max(0, min(timeout/2, 2*time.Minute))
}

func (p *ProjectLeases) rememberWarm(key leaseKey, box *sdk.Sandbox, timeout time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rememberWarmLocked(key, box, timeout)
}

func (p *ProjectLeases) rememberWarmLocked(key leaseKey, box *sdk.Sandbox, timeout time.Duration) {
	window := warmWindow(timeout)
	if window <= 0 {
		return
	}
	if p.warm == nil {
		p.warm = make(map[leaseKey]warmSandbox)
	}
	p.warm[key] = warmSandbox{id: box.ID, box: box, timeout: timeout, expiresAt: time.Now().Add(window)}
}

func (p *ProjectLeases) warmBox(key leaseKey, id string, timeout time.Duration) *sdk.Sandbox {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.warm[key]
	if !ok {
		return nil
	}
	if !time.Now().Before(entry.expiresAt) {
		delete(p.warm, key)
		return nil
	}
	if entry.id == id && entry.timeout == timeout {
		return entry.box
	}
	return nil
}

func (p *ProjectLeases) evictWarm(key leaseKey, id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.evictWarmLocked(key, id)
}

func (p *ProjectLeases) evictWarmLocked(key leaseKey, id string) {
	if id == "" || p.warm[key].id == id {
		delete(p.warm, key)
	}
}

// update runs under the project's gate. A reconnect updates an existing
// renewal task without starting one for a workspace inspection.
func (p *ProjectLeases) update(key leaseKey, box *sdk.Sandbox, window time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if box == nil || p.warm[key].id != box.ID {
		p.evictWarmLocked(key, "")
	}
	lease := p.active[key]
	if lease == nil {
		return
	}
	if box == nil || lease.box.ID != box.ID || window/3 <= 0 {
		delete(p.active, key)
		lease.stop()
		return
	}
	lease.box, lease.window, lease.refresh = box, window, box.RefreshTimeout
	close(lease.changed)
	lease.changed = make(chan struct{})
}

func (p *ProjectLeases) retain(ctx context.Context, key leaseKey, workspace *projectWorkspace, window time.Duration) {
	if window/3 <= 0 {
		return
	}
	p.mu.Lock()
	lease := p.active[key]
	if lease == nil {
		lifetime, stop := context.WithCancel(context.Background())
		lease = &projectLease{box: workspace.box, window: window, refresh: workspace.refresh,
			changed: make(chan struct{}), stop: stop, done: make(chan struct{})}
		if p.active == nil {
			p.active = make(map[leaseKey]*projectLease)
		}
		p.active[key] = lease
		go p.renew(lifetime, key, lease)
	}
	lease.users++
	p.mu.Unlock()

	release := sync.OnceValue(func() <-chan struct{} {
		p.mu.Lock()
		defer p.mu.Unlock()
		lease.users--
		if lease.users != 0 {
			return nil
		}
		if p.active[key] == lease {
			delete(p.active, key)
		}
		lease.stop()
		return lease.done
	})
	stop := context.AfterFunc(ctx, func() { release() })
	workspace.releaseLease = func(ctx context.Context) error {
		stop()
		if done := release(); done != nil {
			select {
			case <-done:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
}

func (p *ProjectLeases) renew(ctx context.Context, key leaseKey, lease *projectLease) {
	defer close(lease.done)
	for ctx.Err() == nil {
		p.mu.Lock()
		box, window, changed, refresh := lease.box, lease.window, lease.changed, lease.refresh
		p.mu.Unlock()
		timer := time.NewTimer(min(renewEvery, window/3))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-changed:
			timer.Stop()
			continue
		case <-timer.C:
		}

		request, cancel := context.WithTimeout(ctx, apiTimeout)
		release, err := p.gates.Acquire(request, key, true)
		if err == nil {
			// A reconnect could apply a new timeout while this tick waited.
			p.mu.Lock()
			current := p.active[key] == lease && lease.changed == changed
			p.mu.Unlock()
			if current {
				err = refresh(request, window)
				p.mu.Lock()
				// The refresh can overlap a reconnect. Keep the newer handle
				// when the active lease changed while the request was in flight.
				if err == nil && p.active[key] == lease && lease.changed == changed {
					p.rememberWarmLocked(key, box, window)
				}
				p.mu.Unlock()
			}
			release()
		}
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Warn("renew E2B workspace lease", "sandbox_id", box.ID, "error", err)
		}
	}
}

func (w *projectWorkspace) Close(ctx context.Context) error {
	var err error
	if w.releaseLease != nil {
		err = w.releaseLease(ctx)
	}
	return errors.Join(err, w.Workspace.Close(ctx))
}

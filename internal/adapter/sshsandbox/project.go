package sshsandbox

import (
	"context"
	"errors"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/timing"
)

const provisionTimeout = 2 * time.Minute

func (p *Provider) Acquire(ctx context.Context, spec sandbox.Spec) (sandbox.Workspace, error) {
	if spec.Policy != sandbox.Shared {
		return nil, sandbox.ErrPolicy
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, provisionTimeout)
		defer cancel()
	}
	release, err := p.lockProject(ctx, spec)
	if err != nil {
		return nil, err
	}
	defer release()
	ws, err := p.openProject(ctx, spec, func(ws *workspace) error {
		stop := context.AfterFunc(ctx, ws.abortTransport)
		defer stop()
		return p.ensureRunning(ctx, ws, spec)
	})
	if err != nil {
		return nil, err
	}
	ws.shared = true
	return ws, nil
}

func (p *Provider) OpenProject(ctx context.Context, spec sandbox.Spec) (sandbox.Workspace, error) {
	ws, err := p.openProject(ctx, spec, func(ws *workspace) error { return ws.requireRunningProject(ctx) })
	if err != nil {
		return nil, err
	}
	return ws, nil
}

func (p *Provider) InspectProject(ctx context.Context, spec sandbox.Spec, inspect func(context.Context, sandbox.Workspace) error) error {
	ws, err := p.openProject(ctx, spec, func(ws *workspace) error {
		// A successful inspection already proved the container could run the
		// command. On failure, distinguish a missing or stopped container from
		// an ordinary workspace error, such as a path that does not exist.
		err := inspect(ctx, ws)
		if err == nil || ws.discard.Load() || ctx.Err() != nil {
			return err
		}
		if statusErr := ws.requireRunningProject(ctx); statusErr != nil {
			return statusErr
		}
		return err
	})
	if err != nil {
		return err
	}
	defer timing.Start(ctx, "workspace_release")()
	// Keep an acknowledged inspection successful if lease cleanup fails.
	_ = ws.Close(ctx)
	return nil
}

func (p *Provider) openProject(ctx context.Context, spec sandbox.Spec, prepare func(*workspace) error) (*workspace, error) {
	key := p.connectionKey(spec)
	ws, retry, err := p.tryProject(ctx, spec, key, p.projects.take(key), prepare)
	if retry {
		// A transport can fail after Docker acted, including on its first use.
		// Provisioning checks the same container again before making changes.
		ws, _, err = p.tryProject(ctx, spec, key, nil, prepare)
	}
	return ws, err
}

func (p *Provider) tryProject(
	ctx context.Context, spec sandbox.Spec, key projectConnectionKey, conn *projectConnection, prepare func(*workspace) error,
) (lease *workspace, retry bool, err error) {
	if conn == nil {
		client, err := p.connectClient(ctx)
		if err != nil {
			return nil, false, err
		}
		conn = &projectConnection{client: client, opened: time.Now()}
	}
	ws := p.newWorkspace(conn.client, spec)
	ws.release = func() error { return p.projects.put(key, conn) }
	defer func() {
		if lease == nil {
			_ = ws.Close(ctx)
		}
	}()
	if err := prepare(ws); err != nil {
		return nil, ws.discard.Load() && ctx.Err() == nil, err
	}
	return ws, false, nil
}

func (w *workspace) requireRunningProject(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	// NewSession can block before a channel exists to cancel.
	stop := context.AfterFunc(ctx, w.abortTransport)
	status, err := w.status(ctx)
	stop()
	if ctx.Err() != nil {
		w.discard.Store(true)
		return ctx.Err()
	}
	if err == nil && status.State != sandbox.ProjectRunning {
		return sandbox.ErrWorkspaceMissing
	}
	return err
}

func (p *Provider) ProjectStatus(ctx context.Context, spec sandbox.Spec) (sandbox.ProjectStatus, error) {
	ws, status, err := p.openProjectStatus(ctx, spec)
	if err != nil {
		return status, err
	}
	_ = ws.Close(ctx)
	return status, nil
}

func (p *Provider) openProjectStatus(ctx context.Context, spec sandbox.Spec) (*workspace, sandbox.ProjectStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	var status sandbox.ProjectStatus
	ws, err := p.openProject(ctx, spec, func(ws *workspace) error {
		var err error
		status, err = ws.status(ctx)
		return err
	})
	return ws, status, err
}

func (p *Provider) DestroyProject(ctx context.Context, spec sandbox.Spec, expectedID *string) error {
	release, err := p.lockProject(ctx, spec)
	if err != nil {
		return err
	}
	defer release()
	ws, status, err := p.openProjectStatus(ctx, spec)
	if err != nil {
		return err
	}
	defer func() { _ = ws.Close(ctx) }()
	stop := context.AfterFunc(ctx, func() { _ = ws.Close(ctx) })
	defer stop()
	if expectedID != nil && status.ID != *expectedID {
		return sandbox.ErrProjectChanged
	}
	if status.State == sandbox.ProjectNone {
		return nil
	}
	removeErr := ws.docker(ctx, "rm", "--force", "--volumes", "--", status.ID)
	if removeErr == nil {
		return nil
	}
	var remaining sandbox.ProjectStatus
	var checkErr error
	if !ws.discard.Load() {
		remaining, checkErr = ws.status(ctx)
		if checkErr == nil && remaining.State == sandbox.ProjectNone {
			return nil
		}
	}
	if ws.discard.Load() && ctx.Err() == nil {
		// Docker may have removed the container before SSH lost its reply.
		// Recheck on a healthy transport before reporting the outcome.
		stop()
		_ = ws.Close(ctx)
		observed, err := p.ProjectStatus(ctx, spec)
		if err == nil && observed.State == sandbox.ProjectNone {
			return nil
		}
		checkErr = errors.Join(checkErr, err)
	}
	return errors.Join(removeErr, checkErr, ctx.Err())
}

var _ sandbox.ManagedProjectProvider = (*Provider)(nil)
var _ sandbox.ProjectInspector = (*Provider)(nil)

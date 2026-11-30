package e2b

import (
	"context"

	sdk "github.com/eric642/e2b-go-sdk"

	"github.com/OXeu/shinona/internal/sandbox"
)

var _ sandbox.ProjectInspector = (*Provider)(nil)

func (p *Provider) InspectProject(ctx context.Context, spec sandbox.Spec, inspect func(context.Context, sandbox.Workspace) error) error {
	key := p.leaseKey(spec)
	release, err := p.leases.gates.Acquire(ctx, key, true)
	if err != nil {
		return err
	}
	project, err := p.loadProject(ctx, spec)
	release()
	if err != nil {
		return err
	}
	if project.id == "" {
		return sandbox.ErrWorkspaceMissing
	}
	if project.tokens.Timeout == p.config.Timeout {
		if box := p.leases.warmBox(key, project.id, p.config.Timeout); box != nil {
			if err, retry := p.inspectWarm(ctx, spec, project, box, inspect); !retry {
				return err
			}
			p.leases.evictWarm(key, project.id)
		}
	}

	ws, err := p.OpenProject(ctx, spec)
	if err != nil {
		return err
	}
	// Keep an acknowledged inspection successful if close fails.
	defer func() { _ = ws.Close(context.WithoutCancel(ctx)) }()
	return inspect(ctx, ws)
}

func (p *Provider) inspectWarm(
	ctx context.Context, spec sandbox.Spec, project projectSandbox, box *sdk.Sandbox,
	inspect func(context.Context, sandbox.Workspace) error,
) (err error, retry bool) {
	ws, tokens, err := p.dataPlane(ctx, box, project.tokens)
	if ws == nil {
		return err, false
	}
	defer func() { _ = ws.Close(context.WithoutCancel(ctx)) }()
	if err == nil {
		if tokens != project.tokens {
			if err := p.saveInspectionExecution(ctx, spec, project.id, tokens); err != nil {
				return err, false
			}
		}
		err = inspect(ctx, ws)
	}
	return err, err != nil && ws.failedTransport() && ctx.Err() == nil
}

func (p *Provider) saveInspectionExecution(ctx context.Context, spec sandbox.Spec, id string, tokens credentials) error {
	// Directory discovery runs outside the gate. Preserve credentials and
	// timeout changes that may have been stored while it was running.
	release, err := p.leases.gates.Acquire(ctx, p.leaseKey(spec), false)
	if err != nil {
		return err
	}
	defer release()
	current, err := p.loadProject(ctx, spec)
	if err != nil || current.id != id {
		return err
	}
	current.tokens.Execution = tokens.Execution
	current.tokens.WorkspaceUser = tokens.WorkspaceUser
	current.tokens.WorkDirectory = tokens.WorkDirectory
	return p.updateProjectCredentials(ctx, spec, id, current.tokens)
}

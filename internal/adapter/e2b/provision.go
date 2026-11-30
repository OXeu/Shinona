package e2b

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	sdk "github.com/eric642/e2b-go-sdk"

	"github.com/OXeu/shinona/internal/sandbox"
)

func (p *Provider) createProject(
	ctx context.Context, spec sandbox.Spec, previous projectSandbox, snapshot string,
) (*projectWorkspace, error) {
	options := sdk.CreateOptions{
		Template:               p.config.Template,
		Timeout:                p.config.Timeout,
		IdempotencyKey:         spec.RunID,
		Lifecycle:              &sdk.LifecycleOptions{OnTimeout: p.config.OnTimeout},
		AllowInternetAccess:    true,
		AllowInternetAccessSet: true,
		// Some self-hosted runtimes issue the traffic token only for private ingress.
		Network: &sdk.NetworkOptions{AllowPublicTraffic: new(false)},
	}
	if spec.Template != "" {
		options.Template = spec.Template
	}
	if snapshot != "" {
		options.Template = snapshot
		options.IdempotencyKey = snapshotKey(spec.RunID, snapshot)
	}
	box, err := p.requestSandbox(ctx, func(ctx context.Context, legacy bool) (*sdk.Sandbox, error) {
		if legacy {
			return p.api.CreateV1(ctx, options)
		}
		return p.api.Create(ctx, options)
	})
	if err != nil {
		if snapshot != "" && isGone(err) {
			return nil, fmt.Errorf("%w: %w", errSnapshotMissing, err)
		}
		return nil, err
	}

	tokens := credentials{RecoverySnapshot: snapshot, Timeout: p.config.Timeout}
	if snapshot != "" {
		tokens.WorkspaceUser, tokens.WorkDirectory = previous.tokens.WorkspaceUser, previous.tokens.WorkDirectory
		tokens.Execution = previous.tokens.Execution
	}
	workspace, tokens, err := p.dataPlane(ctx, box, boxCredentials(box, tokens))
	if err != nil {
		return p.reconcileCreatedProject(ctx, spec, box, err)
	}
	saved, err := p.saveProject(ctx, spec, previous.id, box.ID, tokens)
	if err != nil {
		return p.reconcileCreatedProject(ctx, spec, box, err)
	}
	if saved {
		key := p.leaseKey(spec)
		p.leases.update(key, box, p.config.Timeout)
		p.leases.rememberWarm(key, box, p.config.Timeout)
		return workspace, nil
	}
	return p.reconcileCreatedProject(ctx, spec, box, nil)
}

func (p *Provider) reconcileCreatedProject(
	ctx context.Context, spec sandbox.Spec, box *sdk.Sandbox, failure error,
) (*projectWorkspace, error) {
	// A canceled request can still have created a sandbox. Resolve ownership
	// before cleanup because an idempotent response might already be retained.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.config.CleanupTimeout)
	id, stored, err := p.store.E2BSandbox(cleanup, spec.OwnerID, spec.ProjectID, p.endpoint)
	cancel()
	if err != nil {
		return nil, errors.Join(failure, fmt.Errorf("check retained project sandbox before cleanup: %w", err))
	}
	if id != box.ID {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.config.CleanupTimeout)
		defer cancel()
		if err := p.killSandbox(cleanup, box.ID); err != nil {
			return nil, errors.Join(failure, fmt.Errorf("discard unused E2B sandbox: %w", err))
		}
	}
	if failure != nil || ctx.Err() != nil {
		return nil, errors.Join(failure, ctx.Err())
	}
	current, err := decodeProject(id, stored)
	if err != nil {
		return nil, err
	}
	return p.reconnectProject(ctx, spec, current)
}

func (p *Provider) saveProject(ctx context.Context, spec sandbox.Spec, previousID, id string, tokens credentials) (bool, error) {
	encoded, err := json.Marshal(tokens)
	if err != nil {
		return false, err
	}
	// A canceled turn can still have provisioned a workspace for the project.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.config.CleanupTimeout)
	defer cancel()
	return p.store.SaveE2BSandbox(save, spec.OwnerID, spec.ProjectID, p.endpoint, previousID, id, encoded)
}

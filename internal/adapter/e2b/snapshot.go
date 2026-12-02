package e2b

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	sdk "github.com/eric642/e2b-go-sdk"

	"github.com/OXeu/shinona/internal/sandbox"
)

var _ sandbox.SnapshotProvider = (*Provider)(nil)

func (p *Provider) CreateSnapshot(ctx context.Context, spec sandbox.Spec, tag string) (sandbox.SnapshotArtifact, error) {
	release, err := p.leases.gates.Acquire(ctx, p.leaseKey(spec), false)
	if err != nil {
		return sandbox.SnapshotArtifact{}, err
	}
	defer release()
	id, _, err := p.store.E2BSandbox(ctx, spec.OwnerID, spec.ProjectID, p.endpoint)
	if err != nil {
		return sandbox.SnapshotArtifact{}, err
	}
	if id == "" {
		return sandbox.SnapshotArtifact{}, sandbox.ErrWorkspaceMissing
	}
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	item, err := p.api.CreateSnapshot(ctx, id, sdk.CreateSnapshotOptions{Name: tag, IdempotencyKey: tag})
	if err != nil {
		return sandbox.SnapshotArtifact{}, p.snapshotCreateError(ctx, id, err)
	}
	if item.SnapshotID == "" {
		return sandbox.SnapshotArtifact{}, errors.New("E2B returned an empty snapshot reference")
	}
	return sandbox.SnapshotArtifact{TemplateRef: item.SnapshotID, SourceSandboxID: id}, nil
}

func (p *Provider) snapshotCreateError(ctx context.Context, id string, err error) error {
	switch {
	case hasStatus(err, http.StatusMethodNotAllowed, http.StatusNotImplemented):
		return fmt.Errorf("%w: %w", sandbox.ErrSnapshotUnsupported, err)
	case hasStatus(err, http.StatusGone):
		return fmt.Errorf("%w: %w", sandbox.ErrWorkspaceMissing, err)
	case hasStatus(err, http.StatusNotFound):
		// Older self-hosted runtimes use the same status for a missing route
		// as the snapshot endpoint uses for a missing sandbox.
		_, checkErr := p.api.GetInfo(ctx, id)
		switch {
		case checkErr == nil:
			return fmt.Errorf("%w: %w", sandbox.ErrSnapshotUnsupported, err)
		case isGone(checkErr):
			return fmt.Errorf("%w: %w", sandbox.ErrWorkspaceMissing, err)
		default:
			return errors.Join(err, fmt.Errorf("check E2B source sandbox: %w", checkErr))
		}
	default:
		return fmt.Errorf("create E2B snapshot: %w", err)
	}
}

// DeleteSnapshot verifies the reference against the snapshot API because its
// delete endpoint also accepts ordinary E2B templates.
func (p *Provider) DeleteSnapshot(ctx context.Context, ref string) error {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	pages := p.api.ListSnapshots(ctx)
	for range maxRecoveryPages {
		if !pages.HasNext() {
			return nil
		}
		items, err := pages.NextItems(ctx)
		if err != nil {
			return fmt.Errorf("list E2B snapshots for deletion: %w", err)
		}
		for _, item := range items {
			if item.SnapshotID != "" && (ref == item.SnapshotID || slices.Contains(item.Names, ref)) {
				_, err := p.api.DeleteSnapshot(ctx, item.SnapshotID)
				if isGone(err) {
					return nil
				}
				return err
			}
		}
	}
	if pages.HasNext() {
		return fmt.Errorf("E2B snapshot listing exceeds the %d-page limit", maxRecoveryPages)
	}
	return nil
}

package rest

import (
	"context"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
)

type snapshotsResponse struct {
	Snapshots []run.SandboxSnapshot `json:"snapshots"`
}

type snapshotResponse struct {
	Snapshot run.SandboxSnapshot `json:"snapshot"`
}

type createSnapshotArgs struct {
	resourceID
	Name        string `json:"name"`
	Description string `json:"description"`
}

type snapshotID struct {
	SnapshotID string `uri:"snapshotId"`
}

type applySnapshotArgs struct {
	resourceID
	snapshotID
}

func (r *handler) snapshots(ctx context.Context) (snapshotsResponse, error) {
	items, err := r.service.ListSnapshots(ctx, auth.CurrentUser(ctx).ID)
	if items == nil {
		items = []run.SandboxSnapshot{}
	}
	return snapshotsResponse{Snapshots: items}, r.apiError(err)
}

func (r *handler) createSnapshot(ctx context.Context, args createSnapshotArgs) (snapshotResponse, error) {
	item, err := r.service.CreateProjectSnapshot(ctx, auth.CurrentUser(ctx).ID, projectID(args.ID), args.Name, args.Description)
	return snapshotResponse{Snapshot: item}, r.apiError(err)
}

func (r *handler) applySnapshot(ctx context.Context, args applySnapshotArgs) error {
	return r.apiError(r.service.ApplySnapshotToProject(ctx, auth.CurrentUser(ctx).ID, projectID(args.ID), args.SnapshotID))
}

func (r *handler) deleteSnapshot(ctx context.Context, args snapshotID) error {
	return r.apiError(r.service.DeleteSnapshot(ctx, auth.CurrentUser(ctx).ID, args.SnapshotID))
}

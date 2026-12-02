package sandbox

import (
	"context"
	"errors"
)

var (
	ErrSnapshotUnsupported = errors.New("sandbox snapshots are not supported by this provider")
	ErrSnapshotNotFound    = errors.New("sandbox snapshot not found")
)

// SnapshotArtifact describes a reusable provider template. SizeBytes is zero
// when the provider does not report a size.
type SnapshotArtifact struct {
	TemplateRef     string
	SourceSandboxID string
	SizeBytes       int64
}

// SnapshotProvider captures an existing project sandbox as a reusable template.
type SnapshotProvider interface {
	CreateSnapshot(ctx context.Context, spec Spec, tag string) (SnapshotArtifact, error)
	DeleteSnapshot(ctx context.Context, ref string) error
}

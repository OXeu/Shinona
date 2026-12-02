package run

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OXeu/shinona/internal/sandbox"
)

const (
	MaxSnapshotsPerAccount = 20
	MaxSnapshotNameRunes   = 80
	MaxSnapshotDescRunes   = 280
)

var (
	ErrSnapshotNotFound    = sandbox.ErrSnapshotNotFound
	ErrSnapshotInvalid     = errors.New("invalid sandbox snapshot")
	ErrSnapshotQuota       = errors.New("sandbox snapshot quota reached")
	ErrSnapshotUnsupported = sandbox.ErrSnapshotUnsupported
)

type SandboxSnapshot struct {
	ID              string    `json:"id"`
	OwnerID         string    `json:"ownerId"`
	ProjectID       string    `json:"projectId"`
	Name            string    `json:"name"`
	Description     string    `json:"description"`
	Provider        string    `json:"provider"`
	TemplateRef     string    `json:"templateRef"`
	SourceSandboxID string    `json:"sourceSandboxId"`
	SizeBytes       int64     `json:"sizeBytes"`
	CreatedAt       time.Time `json:"createdAt"`
}

type SnapshotStore interface {
	ListSnapshots(ctx context.Context, ownerID string) ([]SandboxSnapshot, error)
	GetSnapshot(ctx context.Context, ownerID, id string) (SandboxSnapshot, error)
	// CreateSnapshot checks the account quota atomically with the insert.
	CreateSnapshot(ctx context.Context, snap SandboxSnapshot) (SandboxSnapshot, error)
	DeleteSnapshot(ctx context.Context, ownerID, id string) error
	CountSnapshots(ctx context.Context, ownerID string) (int64, error)
}

func (s *Service) ListSnapshots(ctx context.Context, owner string) ([]SandboxSnapshot, error) {
	if s.stores.Snapshots == nil {
		return nil, ErrSnapshotUnsupported
	}
	return s.stores.Snapshots.ListSnapshots(ctx, owner)
}

func (s *Service) CreateProjectSnapshot(ctx context.Context, owner, projectID, name, description string) (SandboxSnapshot, error) {
	store := s.stores.Snapshots
	if store == nil {
		return SandboxSnapshot{}, ErrSnapshotUnsupported
	}
	if owner == "" || strings.TrimSpace(name) == "" || !validSnapshotText(name, MaxSnapshotNameRunes) ||
		!validSnapshotText(description, MaxSnapshotDescRunes) {
		return SandboxSnapshot{}, ErrSnapshotInvalid
	}
	count, err := store.CountSnapshots(ctx, owner)
	if err != nil {
		return SandboxSnapshot{}, err
	}
	if count >= MaxSnapshotsPerAccount {
		return SandboxSnapshot{}, ErrSnapshotQuota
	}

	draft := SandboxSnapshot{OwnerID: owner, ProjectID: projectID, Name: strings.TrimSpace(name), Description: description}
	var created SandboxSnapshot
	err = s.changeProjectSandbox(ctx, owner, projectID, func(ctx context.Context, config ProjectSandboxConfig, spec sandbox.Spec) error {
		var err error
		created, err = s.captureSnapshot(ctx, spec, config, draft)
		return err
	})
	return created, err
}

func validSnapshotText(text string, limit int) bool {
	return utf8.ValidString(text) && !strings.ContainsRune(text, 0) && utf8.RuneCountInString(text) <= limit
}

func (s *Service) captureSnapshot(ctx context.Context, spec sandbox.Spec, config ProjectSandboxConfig,
	draft SandboxSnapshot,
) (SandboxSnapshot, error) {
	spec, target, err := configuredProjectTarget(ctx, s.resolve, spec, config)
	if err != nil {
		return SandboxSnapshot{}, err
	}
	provider, ok := target.Provider.(sandbox.SnapshotProvider)
	if !ok {
		return SandboxSnapshot{}, ErrSnapshotUnsupported
	}
	draft.ID, draft.Provider = spec.RunID, target.Name
	digest := sha256.Sum256([]byte(draft.OwnerID + "\x00" + draft.ProjectID + "\x00" + draft.ID))
	artifact, err := provider.CreateSnapshot(ctx, spec, fmt.Sprintf("shinona-snap-%x", digest[:12]))
	if err != nil {
		return SandboxSnapshot{}, err
	}
	draft.TemplateRef, draft.SourceSandboxID, draft.SizeBytes = artifact.TemplateRef, artifact.SourceSandboxID, artifact.SizeBytes
	draft.CreatedAt = time.Now().UTC()
	created, err := s.saveSnapshot(ctx, draft)
	if err != nil && artifact.TemplateRef != "" {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.workspace.Cleanup)
		defer cancel()
		if cleanupErr := provider.DeleteSnapshot(cleanup, artifact.TemplateRef); cleanupErr != nil &&
			!errors.Is(cleanupErr, sandbox.ErrSnapshotNotFound) {
			err = errors.Join(err, fmt.Errorf("discard unsaved sandbox snapshot: %w", cleanupErr))
		}
	}
	return created, err
}

func (s *Service) saveSnapshot(ctx context.Context, draft SandboxSnapshot) (SandboxSnapshot, error) {
	if draft.Provider == "" || !ValidTemplateName(draft.TemplateRef) || draft.SourceSandboxID == "" || draft.SizeBytes < 0 {
		return SandboxSnapshot{}, ErrSnapshotInvalid
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), completionWriteTimeout)
	defer cancel()
	return s.stores.Snapshots.CreateSnapshot(save, draft)
}

// DeleteSnapshot removes the metadata when its provider is gone or the remote
// artifact is already absent. Other provider failures leave the record available for retry.
func (s *Service) DeleteSnapshot(ctx context.Context, owner, id string) error {
	if s.stores.Snapshots == nil {
		return ErrSnapshotUnsupported
	}
	snap, err := s.stores.Snapshots.GetSnapshot(ctx, owner, id)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.workspace.Lifecycle)
	defer cancel()
	target, err := s.resolve(ctx, owner, snap.Provider)
	if err != nil && !errors.Is(err, ErrSandboxProvider) {
		return err
	}
	provider, ok := target.Provider.(sandbox.SnapshotProvider)
	if !ok || err != nil {
		s.log().Warn("skip snapshot cleanup because its provider is unavailable", "snapshot", id, "provider", snap.Provider)
	} else if err := provider.DeleteSnapshot(ctx, snap.TemplateRef); err != nil && !errors.Is(err, sandbox.ErrSnapshotNotFound) {
		return err
	}
	save, stop := context.WithTimeout(context.WithoutCancel(ctx), completionWriteTimeout)
	defer stop()
	return s.stores.Snapshots.DeleteSnapshot(save, owner, id)
}

func (s *Service) ApplySnapshotToProject(ctx context.Context, owner, projectID, snapshotID string) error {
	if s.stores.Snapshots == nil {
		return ErrSnapshotUnsupported
	}
	snap, err := s.stores.Snapshots.GetSnapshot(ctx, owner, snapshotID)
	if err != nil {
		return err
	}
	_, current, err := s.projectSandboxConfig(ctx, owner, projectID)
	if err != nil {
		return err
	}
	next := current
	next.Provider, next.Template = snap.Provider, snap.TemplateRef
	return s.SaveProjectSandbox(ctx, owner, projectID, next, "", &ProjectSandboxExpectation{Config: current})
}

package run

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OXeu/shinona/internal/sandbox"
)

const (
	MaxPersistedArtifactBytes = 4 << 20
	MaxArtifactSummaryRunes   = 280
)

var (
	ErrArtifactNotFound = errors.New("artifact not found")
	ErrArtifactExpired  = errors.New("the artifact is no longer available in the workspace")
	ErrArtifactInvalid  = errors.New("invalid artifact")
)

type Artifact struct {
	ID        string    `json:"id"`
	OwnerID   string    `json:"ownerId"`
	SessionID string    `json:"sessionId"`
	TurnID    string    `json:"turnId"`
	Path      string    `json:"path"`
	Name      string    `json:"name"`
	MediaType string    `json:"mediaType"`
	SizeBytes int64     `json:"sizeBytes"`
	Persisted bool      `json:"persisted"`
	Summary   string    `json:"summary"`
	CreatedAt time.Time `json:"createdAt"`
}

type ArtifactSummary struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	SizeBytes int64  `json:"sizeBytes"`
	Persisted bool   `json:"persisted"`
}

type ArtifactStore interface {
	CreateArtifact(ctx context.Context, artifact Artifact, data []byte) (Artifact, error)
	// GetArtifact returns nil data for a live artifact.
	GetArtifact(ctx context.Context, ownerID, id string) (Artifact, []byte, error)
	ListSessionArtifacts(ctx context.Context, ownerID, sessionID string) ([]Artifact, error)
	ListTurnArtifacts(ctx context.Context, ownerID, turnID string) ([]Artifact, error)
	DeleteArtifact(ctx context.Context, ownerID, id string) error
}

func ValidArtifactPath(name string) bool {
	return name != "." && !strings.ContainsRune(name, '\\') && sandbox.ValidWorkspaceRelativePath(name)
}

func (a Artifact) Validate(data []byte) error {
	if a.OwnerID == "" || a.SessionID == "" || a.TurnID == "" || !ValidArtifactPath(a.Path) {
		return fmt.Errorf("%w: owner, session, turn, and workspace file path are required", ErrArtifactInvalid)
	}
	if a.Name == "" || a.Name == "." || a.Name == ".." || strings.ContainsAny(a.Name, "/\\\x00\r\n") || !utf8.ValidString(a.Name) {
		return fmt.Errorf("%w: use a display filename", ErrArtifactInvalid)
	}
	if !utf8.ValidString(a.Summary) || utf8.RuneCountInString(a.Summary) > MaxArtifactSummaryRunes {
		return fmt.Errorf("%w: the summary must be at most %d characters", ErrArtifactInvalid, MaxArtifactSummaryRunes)
	}
	if a.SizeBytes < 0 || !a.Persisted && len(data) != 0 ||
		a.Persisted && (a.SizeBytes != int64(len(data)) || a.SizeBytes > MaxPersistedArtifactBytes) {
		return fmt.Errorf("%w: the file size and stored content do not match", ErrArtifactInvalid)
	}
	return nil
}

func (s *Service) CreateArtifact(ctx context.Context, artifact Artifact, data []byte) (Artifact, error) {
	if s.stores.Artifacts == nil {
		return Artifact{}, ErrArtifactInvalid
	}
	return s.stores.Artifacts.CreateArtifact(ctx, artifact, data)
}

func (s *Service) GetArtifact(ctx context.Context, ownerID, id string) (Artifact, []byte, error) {
	if s.stores.Artifacts == nil {
		return Artifact{}, nil, ErrArtifactNotFound
	}
	return s.stores.Artifacts.GetArtifact(ctx, ownerID, id)
}

func (s *Service) ListSessionArtifacts(ctx context.Context, ownerID, sessionID string) ([]Artifact, error) {
	if s.stores.Artifacts == nil {
		return []Artifact{}, nil
	}
	return s.stores.Artifacts.ListSessionArtifacts(ctx, ownerID, sessionID)
}

func (s *Service) ListTurnArtifacts(ctx context.Context, ownerID, turnID string) ([]Artifact, error) {
	if s.stores.Artifacts == nil {
		return []Artifact{}, nil
	}
	return s.stores.Artifacts.ListTurnArtifacts(ctx, ownerID, turnID)
}

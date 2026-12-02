package run

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/OXeu/shinona/internal/sandbox"
)

func TestReadArtifactSurvivesOnlyWhenPersisted(t *testing.T) {
	ctx := t.Context()
	const owner, session, id = "owner", "session", "artifact"
	repo := workspaceTestRepository{projects: map[sessionKey]string{{owner: owner, id: session}: ""}}
	store := &artifactReadStore{item: Artifact{ID: id, OwnerID: owner, SessionID: session, Path: "file.bin", SizeBytes: 4}}
	resolve := func(context.Context, string, string) (Target, error) {
		return Target{Provider: timedWorkspaceProvider{open: func(context.Context) (sandbox.Workspace, error) {
			return nil, sandbox.ErrWorkspaceMissing
		}}}, nil
	}
	service := NewService(ServiceStores{Sessions: repo, Projects: repo, Artifacts: store}, resolve,
		func() string { return "test-lease" }, &Controls{}, nil, DefaultWorkspaceTimeouts())
	use := func(_ Artifact, reader io.Reader) error {
		if data, err := io.ReadAll(reader); err != nil || string(data) != "data" {
			t.Fatalf("download read = %q, %v", data, err)
		}
		return nil
	}
	if err := service.ReadArtifact(ctx, "other", id, use); !errors.Is(err, ErrArtifactNotFound) {
		t.Errorf("cross-owner download = %v", err)
	}
	if err := service.ReadArtifact(ctx, owner, id, use); !errors.Is(err, ErrArtifactExpired) {
		t.Errorf("live download with destroyed sandbox = %v", err)
	}
	store.item.Persisted = true
	if err := service.ReadArtifact(ctx, owner, id, use); err != nil {
		t.Errorf("persisted download = %v", err)
	}
}

type artifactReadStore struct {
	ArtifactStore
	item Artifact
}

func (s *artifactReadStore) GetArtifact(_ context.Context, owner, id string) (Artifact, []byte, error) {
	if s.item.OwnerID != owner || s.item.ID != id {
		return Artifact{}, nil, ErrArtifactNotFound
	}
	if s.item.Persisted {
		return s.item, []byte("data"), nil
	}
	return s.item, nil, nil
}

func TestArtifactSummaryLength(t *testing.T) {
	item := Artifact{OwnerID: "owner", SessionID: "session", TurnID: "turn", Path: "report", Name: "report"}
	item.Summary = strings.Repeat("界", MaxArtifactSummaryRunes)
	if err := item.Validate(nil); err != nil {
		t.Fatal(err)
	}
	item.Summary += "界"
	if err := item.Validate(nil); !errors.Is(err, ErrArtifactInvalid) {
		t.Errorf("too-long summary = %v", err)
	}
}

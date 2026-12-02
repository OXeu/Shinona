package run

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

func TestCreateProjectSnapshotValidation(t *testing.T) {
	tests := []struct {
		label, name, desc string
		count             int64
		wantErr           error
	}{
		{label: "missing name", name: " ", wantErr: ErrSnapshotInvalid},
		{label: "long name", name: strings.Repeat("界", MaxSnapshotNameRunes+1), wantErr: ErrSnapshotInvalid},
		{label: "long description", name: "Capture", desc: strings.Repeat("界", MaxSnapshotDescRunes+1), wantErr: ErrSnapshotInvalid},
		{label: "invalid UTF-8", name: "Capture", desc: "\xff", wantErr: ErrSnapshotInvalid},
		{label: "quota", name: "Capture", count: MaxSnapshotsPerAccount, wantErr: ErrSnapshotQuota},
	}
	for _, tt := range tests {
		t.Run(tt.label, func(t *testing.T) {
			store := &snapshotTestStore{count: tt.count}
			service := NewService(ServiceStores{Snapshots: store}, nil, nil, nil, nil, DefaultWorkspaceTimeouts())
			_, err := service.CreateProjectSnapshot(t.Context(), "owner", "project", tt.name, tt.desc)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("create error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestCreateProjectSnapshotUsesExclusiveLeaseAndCleansUp(t *testing.T) {
	const owner, project = "owner", "project"
	key := sandbox.ProjectKey{OwnerID: owner, ProjectID: project}
	store := &snapshotTestStore{}
	controls := &Controls{}
	repo := &snapshotTestProject{config: ProjectSandboxConfig{Provider: "ssh:personal", Template: "base"}}
	artifact := sandbox.SnapshotArtifact{SourceSandboxID: "original-box", TemplateRef: "shinona-snapshot:tag", SizeBytes: 123}
	var savedTag, deletedRef string
	var storeLocked bool
	locks := projectLockCalls{
		acquire: func(_ context.Context, _, _, _ string, _ time.Time, _ time.Duration) (bool, error) {
			storeLocked = true
			return true, nil
		},
		release: func(context.Context, string, string, string) error {
			storeLocked = false
			return nil
		},
	}
	provider := &snapshotTestProvider{}
	provider.create = func(_ context.Context, spec sandbox.Spec, tag string) (sandbox.SnapshotArtifact, error) {
		if release, ok := controls.leases.TryAcquire(key, true); ok {
			release()
			t.Error("shared project lease was available during capture")
		}
		if !storeLocked || spec.ProjectKey() != key || spec.Template != "base" || spec.Policy != sandbox.Shared {
			t.Errorf("snapshot spec = %+v, database project locked = %v", spec, storeLocked)
		}
		if !regexp.MustCompile(`^shinona-snap-[0-9a-f]{24}$`).MatchString(tag) || savedTag != "" && tag != savedTag {
			t.Errorf("unexpected or inconsistent snapshot tag %q", tag)
		}
		savedTag = tag
		return artifact, nil
	}
	provider.delete = func(ctx context.Context, ref string) error {
		_, bounded := ctx.Deadline()
		if ctx.Err() != nil || !bounded || !storeLocked {
			t.Error("snapshot cleanup needs a live, bounded context under the project lease")
		}
		deletedRef = ref
		return nil
	}
	resolve := func(_ context.Context, account, name string) (Target, error) {
		if account != owner || name != repo.config.Provider {
			t.Errorf("resolve = %q, %q", account, name)
		}
		return Target{Name: name, Provider: provider}, nil
	}
	service := NewService(ServiceStores{Snapshots: store, Projects: repo, ProjectLocks: locks}, resolve,
		func() string { return "unsafe / test id" }, controls, nil, DefaultWorkspaceTimeouts())
	ctx := t.Context()
	release, ok := controls.leases.TryAcquire(key, true)
	if !ok {
		t.Fatal("could not take fixture's shared lease")
	}
	_, err := service.CreateProjectSnapshot(ctx, owner, project, "Capture", "")
	release()
	if !errors.Is(err, ErrWorkspaceBusy) || savedTag != "" {
		t.Fatalf("snapshot with active shared lease = %v, tag = %q", err, savedTag)
	}
	store.createErr = ErrSnapshotQuota
	if _, err := service.CreateProjectSnapshot(ctx, owner, project, "Capture", ""); !errors.Is(err, ErrSnapshotQuota) ||
		deletedRef != artifact.TemplateRef || storeLocked {
		t.Fatalf("failed save = %v, cleanup ref = %q, locked = %v", err, deletedRef, storeLocked)
	}
	store.createErr = nil
	name, desc := strings.Repeat("界", MaxSnapshotNameRunes), strings.Repeat("界", MaxSnapshotDescRunes)
	snap, err := service.CreateProjectSnapshot(ctx, owner, project, name, desc)
	if err != nil || snap.OwnerID != owner || snap.ProjectID != project || snap.Provider != repo.config.Provider ||
		snap.Name != name || snap.Description != desc || snap.TemplateRef != artifact.TemplateRef ||
		snap.SourceSandboxID != artifact.SourceSandboxID || snap.SizeBytes != artifact.SizeBytes || snap.CreatedAt.IsZero() {
		t.Fatalf("capture = %+v, %v", snap, err)
	}
	if list, err := service.ListSnapshots(ctx, owner); err != nil || len(list) != 1 || list[0] != snap {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

func TestDeleteSnapshotProviderFailures(t *testing.T) {
	failure := errors.New("provider cannot delete this snapshot")
	for _, tt := range []struct {
		label     string
		removed   bool
		deleteErr error
		wantErr   error
	}{
		{label: "deleted"},
		{label: "removed provider", removed: true},
		{label: "missing artifact", deleteErr: sandbox.ErrSnapshotNotFound},
		{label: "active provider rejects", deleteErr: failure, wantErr: failure},
	} {
		t.Run(tt.label, func(t *testing.T) {
			store := &snapshotTestStore{snap: SandboxSnapshot{ID: "snap", OwnerID: "owner", Provider: "ssh:server", TemplateRef: "image"}}
			deletions := 0
			resolve := func(_ context.Context, _, name string) (Target, error) {
				if tt.removed {
					return Target{Name: name}, nil
				}
				return Target{Name: name, Provider: &snapshotTestProvider{delete: func(_ context.Context, ref string) error {
					deletions++
					if ref != "image" {
						t.Errorf("delete ref = %q", ref)
					}
					return tt.deleteErr
				}}}, nil
			}
			service := NewService(ServiceStores{Snapshots: store}, resolve, nil, nil, nil, DefaultWorkspaceTimeouts())
			ctx := t.Context()
			if err := service.DeleteSnapshot(ctx, "other", "snap"); !errors.Is(err, ErrSnapshotNotFound) || deletions != 0 {
				t.Fatalf("other account delete = %v, provider deletes = %d", err, deletions)
			}
			err := service.DeleteSnapshot(ctx, "owner", "snap")
			if !errors.Is(err, tt.wantErr) || (store.snap.ID == "") != (tt.wantErr == nil) || (deletions == 0) != tt.removed {
				t.Fatalf("delete = %v, provider deletes = %d, record = %+v", err, deletions, store.snap)
			}
		})
	}
}

func TestApplySnapshotSavesProjectTemplate(t *testing.T) {
	store := &snapshotTestStore{snap: SandboxSnapshot{
		OwnerID: "owner", ID: "snap", ProjectID: "source", Provider: "e2b", TemplateRef: "team/snap:default",
	}}
	repo := &snapshotTestProject{config: ProjectSandboxConfig{Provider: "ssh:server", Template: "base", TimeoutSeconds: 30}}
	destroyed := false
	old := timedWorkspaceProvider{destroy: func(context.Context) error { destroyed = true; return nil }}
	var provisioned sandbox.Spec
	provider := &snapshotTestProvider{acquire: func(spec sandbox.Spec) { provisioned = spec }}
	resolve := func(_ context.Context, _, name string) (Target, error) {
		if name == "ssh:server" {
			return Target{Name: name, Provider: old}, nil
		}
		return Target{Name: name, Provider: provider}, nil
	}
	service := NewService(ServiceStores{Snapshots: store, Projects: repo, ProjectLocks: unlockedProjectFixture{}}, resolve,
		func() string { return "change" }, &Controls{}, nil, DefaultWorkspaceTimeouts())
	ctx := t.Context()
	if err := service.ApplySnapshotToProject(ctx, "other", "destination", "snap"); !errors.Is(err, ErrSnapshotNotFound) || destroyed {
		t.Fatalf("other owner apply = %v, destroyed = %v", err, destroyed)
	}
	if err := service.ApplySnapshotToProject(ctx, "owner", "destination", "snap"); err != nil {
		t.Fatal(err)
	}
	want := ProjectSandboxConfig{Provider: store.snap.Provider, Template: store.snap.TemplateRef, TimeoutSeconds: 30}
	if !destroyed || repo.config != want {
		t.Fatalf("apply config = %+v, destroyed = %v", repo.config, destroyed)
	}
	if err := service.CreateProjectSandbox(ctx, "owner", "destination"); err != nil {
		t.Fatal(err)
	}
	if provisioned.Template != want.Template || provisioned.ProjectID != "destination" {
		t.Fatalf("provisioned from %+v", provisioned)
	}
}

type snapshotTestStore struct {
	snap      SandboxSnapshot
	count     int64
	createErr error
}

func (s *snapshotTestStore) ListSnapshots(_ context.Context, owner string) ([]SandboxSnapshot, error) {
	if s.snap.OwnerID == owner {
		return []SandboxSnapshot{s.snap}, nil
	}
	return nil, nil
}

func (s *snapshotTestStore) GetSnapshot(_ context.Context, owner, id string) (SandboxSnapshot, error) {
	if s.snap.OwnerID == owner && s.snap.ID == id {
		return s.snap, nil
	}
	return SandboxSnapshot{}, ErrSnapshotNotFound
}

func (s *snapshotTestStore) CreateSnapshot(_ context.Context, snap SandboxSnapshot) (SandboxSnapshot, error) {
	if s.createErr != nil {
		return SandboxSnapshot{}, s.createErr
	}
	s.snap = snap
	return snap, nil
}

func (s *snapshotTestStore) DeleteSnapshot(ctx context.Context, owner, id string) error {
	if _, err := s.GetSnapshot(ctx, owner, id); err != nil {
		return err
	}
	s.snap = SandboxSnapshot{}
	return nil
}

func (s *snapshotTestStore) CountSnapshots(context.Context, string) (int64, error) {
	return s.count, nil
}

type snapshotTestProject struct {
	projectCleanupRepository
	config ProjectSandboxConfig
}

func (r *snapshotTestProject) ProjectSandboxConfig(context.Context, string, string) (*ProjectSandboxConfig, error) {
	return &r.config, nil
}

func (r *snapshotTestProject) SaveProjectSandboxConfig(_ context.Context, _, _ string, config ProjectSandboxConfig) error {
	r.config = config
	return nil
}

type snapshotTestProvider struct {
	timedWorkspaceProvider
	create  func(context.Context, sandbox.Spec, string) (sandbox.SnapshotArtifact, error)
	delete  func(context.Context, string) error
	acquire func(sandbox.Spec)
}

func (p *snapshotTestProvider) CreateSnapshot(ctx context.Context, spec sandbox.Spec, tag string) (sandbox.SnapshotArtifact, error) {
	return p.create(ctx, spec, tag)
}

func (p *snapshotTestProvider) DeleteSnapshot(ctx context.Context, ref string) error {
	return p.delete(ctx, ref)
}

func (p *snapshotTestProvider) Acquire(_ context.Context, spec sandbox.Spec) (sandbox.Workspace, error) {
	p.acquire(spec)
	return timedWorkspace{close: func(context.Context) error { return nil }}, nil
}

func (p *snapshotTestProvider) WithIdleTimeout(sandbox.IdleTimeout) sandbox.ManagedProjectProvider {
	return p
}

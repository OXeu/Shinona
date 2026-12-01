package run

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

var (
	ErrProjectSandboxConfig  = errors.New("invalid project sandbox settings")
	ErrProjectSandboxCleanup = errors.New("could not clean up the previous project sandbox")
	ErrSandboxProvider       = errors.New("the sandbox provider is unavailable")
	templateName             = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/@:-]{0,254}$`)
)

type ProjectSandboxConfig struct {
	Provider       string
	Template       string
	TimeoutSeconds int
	OnTimeout      string
}

type ProjectSandbox struct {
	Project       Project
	Config        ProjectSandboxConfig
	Effective     ProjectSandboxConfig
	ProviderLabel string
	Providers     []Target
	Status        sandbox.ProjectStatus
}

type ProjectSandboxSelection struct {
	Provider  string
	SandboxID string
}

type ProjectSandboxExpectation struct {
	Config    ProjectSandboxConfig
	SandboxID *string
}

func projectTarget(ctx context.Context, repo ProjectSandboxRepository, resolve ResolveTarget, spec sandbox.Spec,
	backend string, provision bool,
) (sandbox.Spec, Target, error) {
	config, err := repo.ProjectSandboxConfig(ctx, spec.OwnerID, spec.ProjectID)
	if err != nil {
		return sandbox.Spec{}, Target{}, err
	}
	if config == nil {
		target, err := resolve(ctx, spec.OwnerID, backend)
		if err != nil {
			return sandbox.Spec{}, Target{}, err
		}
		if _, managed := target.Provider.(sandbox.ManagedProjectProvider); !managed || !provision {
			return spec, target, nil
		}
		saved, err := repo.RememberProjectSandboxProvider(ctx, spec.OwnerID, spec.ProjectID, target.Name)
		if err != nil {
			return sandbox.Spec{}, Target{}, err
		}
		config = &saved
	}
	return configuredProjectTarget(ctx, resolve, spec, *config)
}

func configuredProjectTarget(ctx context.Context, resolve ResolveTarget, spec sandbox.Spec,
	config ProjectSandboxConfig,
) (sandbox.Spec, Target, error) {
	target, err := resolve(ctx, spec.OwnerID, config.Provider)
	if err != nil {
		return sandbox.Spec{}, Target{}, err
	}
	spec.Template = config.Template
	target.Provider, err = config.configureIdleTimeout(target.Provider)
	return spec, target, err
}

// ValidTemplateName reports whether name is a valid sandbox template or image name.
func ValidTemplateName(name string) bool {
	return templateName.MatchString(name)
}

func (c ProjectSandboxConfig) configureIdleTimeout(provider sandbox.Provider) (sandbox.Provider, error) {
	if c.TimeoutSeconds == 0 && c.OnTimeout == "" {
		return provider, nil
	}
	managed, ok := provider.(sandbox.IdleTimeoutProvider)
	if !ok {
		return nil, ErrProjectSandboxConfig
	}
	return managed.WithIdleTimeout(sandbox.IdleTimeout{After: time.Duration(c.TimeoutSeconds) * time.Second, Action: c.OnTimeout}), nil
}

func (c ProjectSandboxConfig) effective(target Target) ProjectSandboxConfig {
	c.Provider = target.Name
	if c.Template == "" {
		c.Template = target.Defaults.Template
	}
	if c.TimeoutSeconds == 0 {
		c.TimeoutSeconds = target.Defaults.TimeoutSeconds
	}
	if c.OnTimeout == "" {
		c.OnTimeout = target.Defaults.OnTimeout
	}
	return c
}

func (s *Service) ProjectSandbox(ctx context.Context, owner, id string) (ProjectSandbox, error) {
	ctx, cancel := context.WithTimeout(ctx, s.workspace.Operation)
	defer cancel()
	project, config, err := s.projectSandboxConfig(ctx, owner, id)
	if err != nil {
		return ProjectSandbox{}, err
	}
	target, err := s.resolve(ctx, owner, config.Provider)
	if err != nil {
		return ProjectSandbox{}, err
	}
	providers, err := s.projectTargets(ctx, owner)
	if err != nil {
		return ProjectSandbox{}, err
	}
	result := ProjectSandbox{
		Project: project, Config: config, Effective: config.effective(target),
		ProviderLabel: target.Label, Providers: providers, Status: sandbox.ProjectStatus{State: sandbox.ProjectUnavailable},
	}
	if provider, ok := target.Provider.(sandbox.ManagedProjectProvider); ok {
		if config.Provider == "" {
			result.Status.State = sandbox.ProjectNone
			return result, nil
		}
		status, err := provider.ProjectStatus(ctx, sandbox.Spec{OwnerID: owner, ProjectID: id})
		if err == nil {
			result.Status = status
		} else {
			s.log().Warn("check project sandbox status", "provider", target.Name, "error", err)
			result.Status.ID = status.ID
		}
	}
	return result, nil
}

func (s *Service) SaveProjectSandbox(ctx context.Context, owner, id string, next ProjectSandboxConfig,
	skipCleanupFor string, expected *ProjectSandboxExpectation,
) error {
	next.Template = strings.TrimSpace(next.Template)
	if !next.valid() {
		return ErrProjectSandboxConfig
	}
	return s.changeProjectSandbox(ctx, owner, id, func(ctx context.Context, current ProjectSandboxConfig, spec sandbox.Spec) error {
		var expectedID *string
		if expected != nil {
			if current != expected.Config {
				return sandbox.ErrProjectChanged
			}
			expectedID = expected.SandboxID
		}
		target, provider, err := s.managedProjectTarget(ctx, owner, next.Provider)
		if err != nil {
			return err
		}
		if _, ok := provider.(sandbox.IdleTimeoutProvider); !ok && (next.TimeoutSeconds != 0 || next.OnTimeout != "") {
			return ErrProjectSandboxConfig
		}
		next.Provider = target.Name
		if current == next {
			return nil
		}
		if err := s.cleanChangedSandbox(ctx, spec, target, provider, current, next, skipCleanupFor, expectedID); err != nil {
			return err
		}
		save, cancel := context.WithTimeout(context.WithoutCancel(ctx), completionWriteTimeout)
		defer cancel()
		return s.stores.Projects.SaveProjectSandboxConfig(save, owner, id, next)
	})
}

func (c ProjectSandboxConfig) valid() bool {
	return len(c.Provider) <= 64 && (c.Template == "" || ValidTemplateName(c.Template)) &&
		c.TimeoutSeconds >= 0 && c.TimeoutSeconds <= sandbox.MaxTimeoutSeconds &&
		(c.OnTimeout == "" || c.OnTimeout == sandbox.TimeoutPause || c.OnTimeout == sandbox.TimeoutKill)
}

func (s *Service) managedProjectTarget(ctx context.Context, owner, name string) (Target, sandbox.ManagedProjectProvider, error) {
	target, err := s.resolve(ctx, owner, name)
	if err != nil {
		return Target{}, nil, err
	}
	provider, ok := target.Provider.(sandbox.ManagedProjectProvider)
	if !ok {
		return Target{}, nil, ErrSandboxProvider
	}
	return target, provider, nil
}

func (s *Service) cleanChangedSandbox(ctx context.Context, spec sandbox.Spec, target Target, provider sandbox.ManagedProjectProvider,
	current, next ProjectSandboxConfig, skipCleanupFor string, expectedID *string,
) error {
	if skipCleanupFor != "" && (current.Provider != skipCleanupFor || current.Provider == next.Provider) {
		return ErrProjectSandboxConfig
	}
	if current.Provider == "" {
		return nil
	}
	if current.Provider != next.Provider {
		if skipCleanupFor == "" {
			return s.cleanPreviousSandbox(ctx, current.Provider, spec, expectedID)
		}
		s.closeProjectTerminals(ctx, spec.OwnerID, spec.ProjectID)
		return nil
	}
	before, after := current.effective(target), next.effective(target)
	if before.Template != after.Template || before.OnTimeout != after.OnTimeout {
		return s.destroyProjectSandbox(ctx, provider, spec, expectedID)
	}
	return nil
}

func (s *Service) cleanPreviousSandbox(ctx context.Context, name string, spec sandbox.Spec, expectedID *string) error {
	if name == "" {
		s.closeProjectTerminals(ctx, spec.OwnerID, spec.ProjectID)
		return nil
	}
	_, provider, err := s.managedProjectTarget(ctx, spec.OwnerID, name)
	if err == nil {
		err = s.destroyProjectSandbox(ctx, provider, spec, expectedID)
	}
	if err == nil || errors.Is(err, sandbox.ErrProjectChanged) || ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return err
	}
	s.log().Warn("clean up previous project sandbox", "provider", name, "error", err)
	return ErrProjectSandboxCleanup
}

func (s *Service) ResetProjectSandbox(ctx context.Context, owner, id string, recreate bool, selection *ProjectSandboxSelection) error {
	return s.changeProjectSandbox(ctx, owner, id, func(ctx context.Context, config ProjectSandboxConfig, spec sandbox.Spec) error {
		if selection != nil && (selection.Provider != config.Provider || selection.SandboxID == "") {
			return sandbox.ErrProjectChanged
		}
		target, provider, err := s.managedProjectTarget(ctx, owner, config.Provider)
		if err != nil {
			return err
		}
		var expectedID *string
		if selection != nil {
			expectedID = &selection.SandboxID
		}
		if err := s.destroyProjectSandbox(ctx, provider, spec, expectedID); err != nil || !recreate {
			return err
		}
		return s.provisionProjectSandbox(ctx, target.Name, provider, config, spec)
	})
}

func (s *Service) CreateProjectSandbox(ctx context.Context, owner, id string) error {
	return s.changeProjectSandbox(ctx, owner, id, func(ctx context.Context, config ProjectSandboxConfig, spec sandbox.Spec) error {
		target, provider, err := s.managedProjectTarget(ctx, owner, config.Provider)
		if err != nil {
			return err
		}
		return s.provisionProjectSandbox(ctx, target.Name, provider, config, spec)
	})
}

func (s *Service) provisionProjectSandbox(ctx context.Context, name string, provider sandbox.ManagedProjectProvider,
	config ProjectSandboxConfig, spec sandbox.Spec,
) error {
	if config.Provider == "" {
		saved, err := s.stores.Projects.RememberProjectSandboxProvider(ctx, spec.OwnerID, spec.ProjectID, name)
		if err != nil {
			return err
		}
		config = saved
		_, provider, err = s.managedProjectTarget(ctx, spec.OwnerID, config.Provider)
		if err != nil {
			return err
		}
	}
	configured, err := config.configureIdleTimeout(provider)
	if err != nil {
		return err
	}
	spec.Template = config.Template
	ws, err := configured.Acquire(ctx, spec)
	if err != nil {
		return err
	}
	_ = s.workspace.closeResource(context.WithoutCancel(ctx), s.log(), ws.Close)
	return nil
}

func (s *Service) projectSandboxConfig(ctx context.Context, owner, id string) (Project, ProjectSandboxConfig, error) {
	project := Project{OwnerID: owner}
	if id != "" {
		var err error
		project, err = s.stores.Projects.Project(ctx, owner, id)
		if err != nil {
			return Project{}, ProjectSandboxConfig{}, err
		}
	}
	config, err := s.stores.Projects.ProjectSandboxConfig(ctx, owner, id)
	if config == nil || err != nil {
		return project, ProjectSandboxConfig{}, err
	}
	return project, *config, nil
}

func (s *Service) changeProjectSandbox(ctx context.Context, owner, id string,
	change func(context.Context, ProjectSandboxConfig, sandbox.Spec) error,
) error {
	release, ok := s.tryProjectChange(owner, id)
	if !ok {
		return ErrWorkspaceBusy
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, s.workspace.Lifecycle)
	defer cancel()
	spec := sandbox.Spec{RunID: s.newID(), OwnerID: owner, ProjectID: id, Policy: sandbox.Shared}
	if s.stores.ProjectLocks != nil {
		acquired, err := s.stores.ProjectLocks.AcquireProjectLock(ctx, owner, id, spec.RunID, time.Now().UTC(), s.workspace.Lifecycle)
		if err != nil {
			return err
		}
		if !acquired {
			return ErrWorkspaceBusy
		}
		defer s.releaseProjectLock(ctx, spec)
	}
	_, config, err := s.projectSandboxConfig(ctx, owner, id)
	if err != nil {
		return err
	}
	return change(ctx, config, spec)
}

func (s *Service) releaseProjectLock(ctx context.Context, spec sandbox.Spec) {
	release, cancel := context.WithTimeout(context.WithoutCancel(ctx), completionWriteTimeout)
	defer cancel()
	if err := s.stores.ProjectLocks.ReleaseProjectLock(release, spec.OwnerID, spec.ProjectID, spec.RunID); err != nil {
		s.log().Warn("release project lock", "project", spec.ProjectID, "error", err)
	}
}

func (s *Service) tryProjectChange(owner, id string) (func(), bool) {
	key := sandbox.ProjectKey{OwnerID: owner, ProjectID: id}
	lease, ok := s.controls.leases.TryAcquire(key, false)
	if !ok {
		return nil, false
	}
	change, ok := s.projectChanges.TryAcquire(key, false)
	if !ok {
		lease()
		return nil, false
	}
	return func() {
		change()
		lease()
	}, true
}

func (s *Service) destroyProjectSandbox(ctx context.Context, provider sandbox.ManagedProjectProvider, spec sandbox.Spec,
	expectedID *string,
) error {
	if expectedID != nil {
		// The provider also verifies the ID under its provisioning lock immediately before removal.
		status, err := provider.ProjectStatus(ctx, spec)
		if err != nil && (*expectedID == "" || status.ID != *expectedID) {
			return err
		}
		if status.ID != *expectedID {
			return sandbox.ErrProjectChanged
		}
	}
	return provider.DestroyProject(ctx, spec, expectedID)
}

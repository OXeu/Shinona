package rest

import (
	"context"
	"net/http"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
)

type projectSandboxConfig struct {
	Provider       string `json:"provider"`
	Template       string `json:"template"`
	TimeoutSeconds int32  `json:"timeoutSeconds"`
	OnTimeout      string `json:"onTimeout"`
}

func sandboxConfig(config run.ProjectSandboxConfig) projectSandboxConfig {
	return projectSandboxConfig{
		Provider: config.Provider, Template: config.Template,
		TimeoutSeconds: int32(config.TimeoutSeconds), OnTimeout: config.OnTimeout,
	}
}

func (config projectSandboxConfig) domain() run.ProjectSandboxConfig {
	return run.ProjectSandboxConfig{
		Provider: config.Provider, Template: config.Template,
		TimeoutSeconds: int(config.TimeoutSeconds), OnTimeout: config.OnTimeout,
	}
}

type projectSandboxResponse struct {
	Project         projectResponse          `json:"project"`
	Config          projectSandboxConfig     `json:"config"`
	Effective       projectSandboxConfig     `json:"effective"`
	ProviderLabel   string                   `json:"providerLabel"`
	Providers       []projectSandboxProvider `json:"providers"`
	SandboxID       string                   `json:"sandboxId"`
	State           string                   `json:"state"`
	ActiveOnTimeout string                   `json:"activeOnTimeout,omitempty"`
}

type projectSandboxProvider struct {
	projectSandboxConfig
	Label string `json:"label"`
}

func (r *handler) ProjectSandbox(_ context.Context, args resourceID) (peekWork, error) {
	return peekOutput(http.StatusOK, func(ctx context.Context) (projectSandboxResponse, error) {
		return r.projectSandbox(ctx, projectID(args.ID))
	}), nil
}

func (r *handler) projectSandbox(ctx context.Context, id string) (projectSandboxResponse, error) {
	status, err := r.service.ProjectSandbox(ctx, auth.CurrentUser(ctx).ID, id)
	if err != nil {
		return projectSandboxResponse{}, r.apiError(err)
	}
	providers := make([]projectSandboxProvider, len(status.Providers))
	for i, item := range status.Providers {
		config := item.Defaults
		config.Provider = item.Name
		providers[i] = projectSandboxProvider{projectSandboxConfig: sandboxConfig(config), Label: item.Label}
	}
	return projectSandboxResponse{
		Project:   projectResponse{ID: status.Project.ID, Name: status.Project.Name},
		Config:    sandboxConfig(status.Config),
		Effective: sandboxConfig(status.Effective), ProviderLabel: status.ProviderLabel, Providers: providers,
		SandboxID: status.Status.ID, State: string(status.Status.State), ActiveOnTimeout: status.Status.OnTimeout,
	}, nil
}

func (r *handler) SaveProjectSandbox(_ context.Context, args struct {
	ID             string `uri:"id" json:"-"`
	Input          projectSandboxConfig
	SkipCleanupFor *string
	Expected       *struct {
		Config    *projectSandboxConfig `json:"config"`
		SandboxID *string               `json:"sandboxId"`
	} `json:"expected"`
}) (peekWork, error) {
	var skipCleanupFor string
	if args.SkipCleanupFor != nil {
		skipCleanupFor = *args.SkipCleanupFor
	}
	var expected *run.ProjectSandboxExpectation
	if args.Expected != nil {
		if args.Expected.Config == nil {
			return nil, r.apiError(run.ErrProjectSandboxConfig)
		}
		expected = &run.ProjectSandboxExpectation{Config: args.Expected.Config.domain(), SandboxID: args.Expected.SandboxID}
	}
	return peekAction(func(ctx context.Context) error {
		err := r.service.SaveProjectSandbox(ctx, auth.CurrentUser(ctx).ID, projectID(args.ID), args.Input.domain(), skipCleanupFor, expected)
		return r.apiError(err)
	}), nil
}

type projectSandboxReset struct {
	ID        string  `uri:"id"`
	Provider  *string `form:"provider"`
	SandboxID *string `form:"sandboxId"`
}

func (r *handler) DestroyProjectSandbox(_ context.Context, args projectSandboxReset) (peekWork, error) {
	return r.resetProjectSandbox(args, false)
}

func (r *handler) CreateProjectSandbox(ctx context.Context, args resourceID) error {
	err := r.service.CreateProjectSandbox(ctx, auth.CurrentUser(ctx).ID, projectID(args.ID))
	return r.apiError(err)
}

func (r *handler) RecreateProjectSandbox(_ context.Context, args projectSandboxReset) (peekWork, error) {
	return r.resetProjectSandbox(args, true)
}

func (r *handler) resetProjectSandbox(args projectSandboxReset, recreate bool) (peekWork, error) {
	var selection *run.ProjectSandboxSelection
	if args.Provider != nil || args.SandboxID != nil {
		if args.Provider == nil || args.SandboxID == nil || *args.Provider == "" || *args.SandboxID == "" {
			return nil, r.apiError(run.ErrProjectSandboxConfig)
		}
		selection = &run.ProjectSandboxSelection{Provider: *args.Provider, SandboxID: *args.SandboxID}
	}
	return peekAction(func(ctx context.Context) error {
		err := r.service.ResetProjectSandbox(ctx, auth.CurrentUser(ctx).ID, projectID(args.ID), recreate, selection)
		return r.apiError(err)
	}), nil
}

// The default project has an empty ID in the domain model.
func projectID(id string) string {
	if id == "default" {
		return ""
	}
	return id
}

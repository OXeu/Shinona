package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/OXeu/shinona/internal/adapter/e2b"
	"github.com/OXeu/shinona/internal/adapter/httpclient"
	"github.com/OXeu/shinona/internal/adapter/mcp"
	"github.com/OXeu/shinona/internal/adapter/rest"
	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/settings"
)

type runtimeRepository interface {
	settings.Repository
	settings.ModelRepository
	settings.MCPRepository
	settings.SSHRepository
	mcp.OAuthStore
}

type runtime struct {
	*instanceSettings
	*modelRuntime
	*mcpRuntime
	*sshRuntime
	webhookOrigin *url.URL
	pinSettings   pinAgentSettings
}

func (r *runtime) restSettings() rest.Settings {
	return rest.Settings{Instance: r.instanceSettings, Model: r.modelRuntime, MCP: r.mcpRuntime, SSH: r.sshRuntime}
}

func (r *runtime) Close() error {
	r.stopRefresh()
	return r.sshRuntime.Close()
}

type applicationRuntime struct {
	*runtime
	database *sqlstore.Database
}

func openApplicationRuntime(ctx context.Context, logger *slog.Logger, env environment, cleanup time.Duration) (*applicationRuntime, error) {
	repository, err := openDatabase(ctx, env)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	config, err := newRuntime(ctx, repository.Settings, repository.E2B, env, cleanup)
	if err != nil {
		closeApplicationDatabase(logger, repository)
		return nil, err
	}
	return &applicationRuntime{runtime: config, database: repository}, nil
}

func (app *applicationRuntime) close(logger *slog.Logger) {
	if err := app.Close(); err != nil {
		logger.Warn("close idle SSH transports", "error", err)
	}
	closeApplicationDatabase(logger, app.database)
}

func closeApplicationDatabase(logger *slog.Logger, database *sqlstore.Database) {
	if err := database.Close(); err != nil {
		logger.Error("close database", "error", err)
	}
}

func newRuntime(ctx context.Context, repo runtimeRepository, workspaces e2b.WorkspaceStore, environment environment,
	workspaceCleanup time.Duration,
) (*runtime, error) {
	pins, err := configuredPinAgents(environment)
	if err != nil {
		return nil, err
	}
	origin, err := webOrigin(environment.value("SHINONA_WEB_ORIGIN", "http://127.0.0.1:5173"))
	if err != nil {
		return nil, err
	}
	webhookOrigin := origin
	if override := environment.value("SHINONA_WEBHOOK_ORIGIN", ""); override != "" {
		webhookOrigin, err = parseOrigin(override, "SHINONA_WEBHOOK_ORIGIN")
		if err != nil {
			return nil, err
		}
	}
	modelPolicy, err := httpclient.ParseModelPolicy(environment.value("SHINONA_TRUSTED_MODEL_ORIGINS", ""))
	if err != nil {
		return nil, fmt.Errorf("SHINONA_TRUSTED_MODEL_ORIGINS: %w", err)
	}
	sshSettings, err := newSSHRuntime(repo, environment, workspaceCleanup)
	if err != nil {
		return nil, err
	}
	toolOutputLimit, err := configuredToolOutputLimit(environment)
	if err != nil {
		return nil, err
	}
	publicHTTP := httpclient.Public()
	mcpSettings := &mcpRuntime{repo: repo, oauth: mcp.NewOAuth(repo, origin.String()), client: publicHTTP}
	models := newModelRuntime(repo, modelPolicy, mcpSettings, toolOutputLimit)
	instance := &instanceSettings{
		repo: repo, defaults: settings.Defaults(environment.lookup), origin: origin,
		e2bStore: workspaces, e2bCleanup: workspaceCleanup, buildSSH: sshSettings.sshSandboxProvider,
		agent: models.resolveAgent, validateAgent: models.validateAgent,
		e2bHTTP: &http.Client{
			Timeout:       35 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	if err := instance.initialize(ctx); err != nil {
		return nil, err
	}
	return &runtime{
		instanceSettings: instance, modelRuntime: models, mcpRuntime: mcpSettings, sshRuntime: sshSettings,
		webhookOrigin: webhookOrigin, pinSettings: pins,
	}, nil
}

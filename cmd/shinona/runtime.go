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
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/settings"
)

type runtimeRepository interface {
	settings.Repository
	settings.ModelRepository
	settings.MCPRepository
	settings.SSHRepository
	mcp.OAuthStore
	IsActiveAdmin(context.Context, string) (bool, error)
}

type runtime struct {
	*instanceSettings
	*modelRuntime
	*mcpRuntime
	*sshRuntime
	repo          runtimeRepository
	webhookOrigin *url.URL
	pinSettings   pinAgentSettings
}

func (r *runtime) allowPrivateEndpoints(ctx context.Context, owner string) bool {
	if owner == "" || !r.AllowAdminPrivateEndpoints() {
		return false
	}
	if user := auth.CurrentUser(ctx); user.ID == owner {
		return user.Admin && !user.Disabled
	}
	admin, err := r.repo.IsActiveAdmin(ctx, owner)
	return err == nil && admin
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
	publicHTTP := httpclient.Public()
	directHTTP := httpclient.Direct()
	mcpSettings := &mcpRuntime{repo: repo, oauth: mcp.NewOAuth(repo, origin.String()), client: publicHTTP, directClient: directHTTP}
	models := newModelRuntime(repo, modelPolicy, mcpSettings)
	models.directClient = directHTTP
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
	r := &runtime{
		instanceSettings: instance, modelRuntime: models, mcpRuntime: mcpSettings, sshRuntime: sshSettings,
		repo: repo, webhookOrigin: webhookOrigin, pinSettings: pins,
	}
	mcpSettings.allowPrivate = r.allowPrivateEndpoints
	mcpSettings.oauth.SetAllowPrivate(r.allowPrivateEndpoints)
	models.allowPrivate = r.allowPrivateEndpoints
	sshSettings.allowPrivate = r.allowPrivateEndpoints
	return r, nil
}

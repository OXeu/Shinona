package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"
	"uuid"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/a2a"
	"github.com/OXeu/shinona/internal/adapter/chatops"
	"github.com/OXeu/shinona/internal/adapter/httpauth"
	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/adapter/preview"
	"github.com/OXeu/shinona/internal/adapter/rest"
	"github.com/OXeu/shinona/internal/adapter/schedule"
	"github.com/OXeu/shinona/internal/adapter/sessiontransfer"
	"github.com/OXeu/shinona/internal/adapter/terminal"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/web"
)

func init() {
	if _, configured := os.LookupEnv(gin.EnvGinMode); !configured {
		gin.SetMode(gin.ReleaseMode)
	}
}

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := execute(ctx, logger, os.Args[1:])
	stop()
	if err != nil {
		logger.Error("shinona stopped", "error", err)
		os.Exit(1)
	}
}

func newUUIDString() string {
	return uuid.New().String()
}

func serve(ctx context.Context, logger *slog.Logger, environment environment) error {
	steps, err := configuredSteps(environment)
	if err != nil {
		return err
	}
	return serveHTTP(ctx, logger, environment, steps)
}

func serveHTTP(ctx context.Context, logger *slog.Logger, environment environment, steps stepSettings) error {
	authenticationLimits, err := authLimits(environment)
	if err != nil {
		return err
	}
	parallelism, err := environment.boundedInt("SHINONA_AGENT_WORKERS", run.DefaultWorkerConcurrency, 1, 64)
	if err != nil {
		return err
	}
	routesConfig, err := apiConfig(environment)
	if err != nil {
		return err
	}
	previewConfig, err := configuredPreview(environment)
	if err != nil {
		return err
	}
	workspace, err := workspaceTimeouts(environment)
	if err != nil {
		return err
	}
	address, err := listenAddress(environment)
	if err != nil {
		return err
	}
	proxies, err := trustedProxyNetworks(environment.value("SHINONA_TRUSTED_PROXIES", ""))
	if err != nil {
		return err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address)
	if err != nil {
		return err
	}
	defer listener.Close()

	app, err := openApplicationRuntime(ctx, logger, environment, workspace.Cleanup)
	if err != nil {
		return err
	}
	defer app.close(logger)
	config := app.runtime
	lifetime, stop := context.WithCancel(ctx)
	defer stop()
	controls := &run.Controls{}
	stores := app.database.RunStores()
	workers := run.NewLocalStepDispatcher(lifetime, run.StepRunner{
		Stores: stores, Resolve: config.ResolveForAccount, Controls: controls, Workspace: workspace,
		LeaseTTL: steps.leaseTTL, StepBudget: steps.budget, Logger: logger,
	}, parallelism)
	defer workers.Close()
	stores.Dispatcher = workers
	service := run.NewService(stores, config.ResolveForAccount, newUUIDString, controls, config.ProjectTargets, workspace)
	defer service.CloseStepSweeps()
	service.SetSandboxPolicyResolver(config.ResolveSandboxPolicies)
	service.SetAdmissionTargetResolver(config.ResolveForAdmission)
	service.SetLogger(logger)
	routesConfig.Preview, err = newPreviewService(previewConfig, service, logger, config.origin, config.webhookOrigin.Host)
	if err != nil {
		return err
	}
	routesConfig.PinAgents = config.pinAgentServices(lifetime, app.database.PinAgents, service, logger)

	authConfig := func() httpauth.Config {
		current := config.Auth()
		current.AccountDeleted = service.AccountDeleted
		current.TrustedProxies = proxies
		return current
	}
	authHandler := httpauth.NewWithConfig(auth.New(app.database.Accounts, newUUIDString), authConfig, authenticationLimits, logger)
	router := newAPIRouter(lifetime, service, config.restSettings(), authHandler, logger, routesConfig)
	config.registerOAuth(httpserver.GinRoutes{IRoutes: router}, authHandler.RequireUser,
		config.origin.Scheme == "https", logger)
	if err := httpserver.RegisterSPA(router, web.Assets()); err != nil {
		return fmt.Errorf("register embedded frontend: %w", err)
	}
	workers.Start()
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		<-lifetime.Done()
		workers.Close()
	}()
	if err := routesConfig.PinAgents.A2A.Recover(lifetime); err != nil {
		stop()
		routesConfig.PinAgents.A2A.Wait()
		return fmt.Errorf("recover A2A tasks: %w", err)
	}
	webhookDone := make(chan struct{})
	go func() {
		defer close(webhookDone)
		routesConfig.PinAgents.Webhooks.Serve(lifetime)
	}()
	scheduleDone := make(chan struct{})
	go func() {
		defer close(scheduleDone)
		routesConfig.PinAgents.Schedules.Serve(lifetime)
	}()
	chatopsDone := make(chan struct{})
	go func() {
		defer close(chatopsDone)
		routesConfig.PinAgents.ChatOps.Serve(lifetime)
	}()
	// Keep other routes' write deadline when workspace limits are lowered.
	writeWindow := max(run.DefaultWorkspaceTimeouts().Lifecycle, max(workspace.Operation, workspace.Lifecycle)+workspace.Cleanup)
	server := &http.Server{
		Handler:           applicationHTTPHandler(router, config.Host, config.webhookOrigin.Host, previewConfig.origin.Host),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      writeWindow + 15*time.Second,
	}

	serverDone := make(chan error, 1)
	go func() { serverDone <- server.Serve(listener) }()
	logger.Info("shinona API ready", "address", listener.Addr().String(), "mode", config.Mode())

	var serveErr error
	var serving bool
	select {
	case serveErr = <-serverDone:
	case <-ctx.Done():
		serving = true
	}
	stop()
	return shutdownAll(ctx, logger, shutdownTargets{
		server: server, serverDone: serverDone, serving: serving, serveErr: serveErr,
		workerDone: workerDone, webhookDone: webhookDone, a2a: routesConfig.PinAgents.A2A, workspace: workspace, service: service,
		scheduleDone: scheduleDone, schedules: routesConfig.PinAgents.Schedules,
		chatopsDone: chatopsDone, chatops: routesConfig.PinAgents.ChatOps,
	})
}

type shutdownTargets struct {
	server       *http.Server
	serverDone   chan error
	serving      bool
	serveErr     error
	workerDone   chan struct{}
	webhookDone  <-chan struct{}
	scheduleDone <-chan struct{}
	chatopsDone  <-chan struct{}
	a2a          *a2a.Service
	schedules    *schedule.Service
	chatops      *chatops.Service
	workspace    run.WorkspaceTimeouts
	service      *run.Service
}

// shutdownAll drains HTTP requests and waits for worker cleanup before resources close.
// Workers clean up concurrently with HTTP shutdown and have a separate completion grace.
func shutdownAll(ctx context.Context, logger *slog.Logger, targets shutdownTargets) error {
	const httpGrace = 5 * time.Second
	budget := httpGrace + targets.workspace.WorkerShutdownTimeout()
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), budget)
	defer cancel()

	serveErr := targets.serveErr
	httpErr := closeHTTP(shutdown, targets.server, httpGrace)
	if targets.serving {
		select {
		case serveErr = <-targets.serverDone:
		case <-shutdown.Done():
			serveErr = fmt.Errorf("stop HTTP listener: %w", shutdown.Err())
		}
	}
	terminalErr := targets.service.CloseTerminals(shutdown)
	workerErr := closeWorkers(shutdown, targets.workerDone, logger)
	targets.a2a.Wait()
	<-targets.webhookDone
	<-targets.scheduleDone
	targets.schedules.Wait()
	<-targets.chatopsDone
	targets.chatops.Wait()
	return errors.Join(ignoreServerClosed(serveErr), httpErr, terminalErr, workerErr)
}

func waitForWorker(ctx context.Context, done <-chan struct{}) error {
	select {
	case <-done:
		return nil
	default:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("stop agent workers: %w", ctx.Err())
	}
}

func newAPIRouter(ctx context.Context, service *run.Service, settings rest.Settings,
	authHandler *httpauth.Handler, logger *slog.Logger, routesConfig rest.Config,
) *gin.Engine {
	router := gin.New()
	router.RedirectTrailingSlash = false
	router.HandleMethodNotAllowed = true
	router.Use(gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, recovered any) {
		logger.Error("HTTP handler panicked", "error", recovered, "stack", string(debug.Stack()))
		c.AbortWithStatus(http.StatusInternalServerError)
	}))
	routes := httpserver.GinRoutes{IRoutes: router}

	authHandler.Routes(routes, httpserver.SameOriginJSON)
	terminal.Routes(routes, service, authHandler.RequireUser, httpserver.SameOriginJSON, logger)
	routes.Handle("GET "+sessiontransfer.AttachmentPath, authHandler.RequireUser(sessiontransfer.Attachment(service, logger)))
	if pins := routesConfig.PinAgents; pins != nil {
		if pins.A2A != nil {
			pins.A2A.Routes(router)
		}
		if pins.Webhooks != nil {
			pins.Webhooks.Routes(router)
		}
		if pins.ChatOps != nil {
			pins.ChatOps.Routes(router)
		}
	}
	if previews := routesConfig.Preview; previews != nil {
		router.Any("/api/preview/v1/*path", gin.WrapH(previews.ProxyHandler(authHandler.RequireUser)))
		if previews.PreviewOrigin != "" {
			router.Any("/preview/*path", gin.WrapH(previews.IsolatedOriginHandler()))
		}
	}

	api := router.Group(rest.Prefix, authHandler.RequireGinUser)
	routesConfig.Lifetime = ctx
	rest.Register(api, service, settings, logger, routesConfig)
	return router
}

func newPreviewService(config previewSettings, inspect preview.WorkspaceInspector, logger *slog.Logger,
	appOrigin *url.URL, webhookHost string,
) (*preview.Service, error) {
	host := config.origin.Host
	if host != "" && (strings.EqualFold(host, appOrigin.Host) || strings.EqualFold(host, webhookHost)) {
		return nil, errors.New("SHINONA_PREVIEW_ORIGIN must use a separate host from the app and webhooks")
	}
	return &preview.Service{
		Inspector: inspect, AppScheme: appOrigin.Scheme, PreviewOrigin: config.origin.String(), SigningSecret: config.signingSecret,
		AllowWebSocket: !config.disableWS, Logger: logger,
	}, nil
}

func applicationHTTPHandler(router *gin.Engine, appHost func() string, webhookHost, previewHost string) http.Handler {
	var handler http.Handler = router
	additionalHosts := []string{webhookHost}
	if previewHost != "" {
		additionalHosts = append(additionalHosts, previewHost)
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.EqualFold(r.Host, previewHost) && !strings.HasPrefix(r.URL.Path, "/preview/") {
				http.NotFound(w, r)
				return
			}
			router.ServeHTTP(w, r)
		})
	}
	return httpserver.AuthenticatedServerTiming(httpserver.AllowedHost(handler, appHost, additionalHosts...))
}

func ignoreServerClosed(err error) error {
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func closeHTTP(shutdown context.Context, server *http.Server, grace time.Duration) error {
	httpShutdown, cancel := context.WithTimeout(shutdown, grace)
	defer cancel()
	err := server.Shutdown(httpShutdown)
	if err != nil {
		err = errors.Join(err, server.Close())
	}
	return err
}

func closeWorkers(shutdown context.Context, workerDone chan struct{}, logger *slog.Logger) error {
	err := waitForWorker(shutdown, workerDone)
	if err != nil {
		logger.Warn("waiting for agent workers before closing resources", "error", err)
		<-workerDone
	}
	return err
}

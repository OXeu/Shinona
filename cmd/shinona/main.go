package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/OXeu/shinona/internal/adapter/httpauth"
	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/adapter/rest"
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

func serve(ctx context.Context, logger *slog.Logger, environment environment) error {
	hasher, err := passwordHasher(environment)
	if err != nil {
		return err
	}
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

	repository, err := openDatabase(ctx, environment)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() {
		if err := repository.Close(); err != nil {
			logger.Error("close database", "error", err)
		}
	}()

	if err := repository.Conversations.FailInterrupted(ctx, time.Now().UTC()); err != nil {
		return fmt.Errorf("recover interrupted runs: %w", err)
	}

	config, err := newRuntime(ctx, repository.Settings, repository.E2B, environment, workspace.Cleanup)
	if err != nil {
		return err
	}
	defer func() {
		if err := config.Close(); err != nil {
			logger.Warn("close idle SSH transports", "error", err)
		}
	}()
	lifetime, stop := context.WithCancel(ctx)
	defer stop()
	controls := &run.Controls{}
	service := run.NewService(repository.RunStores(), config.ResolveForAccount, uuid.NewString, controls, config.ProjectTargets, workspace)
	service.SetLogger(logger)

	authConfig := func() httpauth.Config {
		current := config.Auth()
		current.AccountDeleted = service.AccountDeleted
		current.TrustedProxies = proxies
		return current
	}
	authHandler := httpauth.NewWithConfig(auth.New(repository.Accounts, hasher, uuid.NewString), authConfig, authenticationLimits, logger)
	router := newAPIRouter(lifetime, config.origin.String(), service, config, authHandler, logger, routesConfig)
	config.registerOAuth(httpserver.GinRoutes{IRoutes: router}, authHandler.RequireUser,
		config.origin.Scheme == "https", logger)
	if err := httpserver.RegisterSPA(router, web.Assets()); err != nil {
		return fmt.Errorf("register embedded frontend: %w", err)
	}
	// Keep other routes' write deadline when workspace limits are lowered.
	writeWindow := max(run.DefaultWorkspaceTimeouts().Lifecycle, max(workspace.Operation, workspace.Lifecycle)+workspace.Cleanup)
	server := &http.Server{
		Handler:           httpserver.AuthenticatedServerTiming(allowedHost(router, config.Host)),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      writeWindow + 15*time.Second,
	}

	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		run.NewWorker(repository.Conversations, repository.Projects, config.ResolveForAccount, logger, controls, parallelism, workspace).Serve(lifetime)
	}()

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
		service: service, workerDone: workerDone, workspace: workspace,
	})
}

type shutdownTargets struct {
	server     *http.Server
	serverDone chan error
	serving    bool
	serveErr   error
	service    *run.Service
	workerDone chan struct{}
	workspace  run.WorkspaceTimeouts
}

// shutdownAll stops the listener, the terminals, and the workers in that order.
// A terminal closes its PTY and workspace sequentially. Workers clean up
// concurrently with HTTP shutdown and have a separate completion grace.
func shutdownAll(ctx context.Context, logger *slog.Logger, targets shutdownTargets) error {
	const httpGrace = 5 * time.Second
	budget := httpGrace + max(2*targets.workspace.Cleanup, targets.workspace.WorkerShutdownTimeout())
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
	terminalErr := closeTerminals(shutdown, targets.service, logger)
	workerErr := closeWorkers(shutdown, targets.workerDone, logger)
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

func newAPIRouter(ctx context.Context, origin string, service *run.Service, app rest.Application,
	authHandler *httpauth.Handler, logger *slog.Logger, config rest.Config,
) *gin.Engine {
	router := gin.New()
	router.RedirectTrailingSlash = false
	router.HandleMethodNotAllowed = true
	router.Use(gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, recovered any) {
		logger.Error("HTTP handler panicked", "error", recovered, "stack", string(debug.Stack()))
		c.AbortWithStatus(http.StatusInternalServerError)
	}))
	routes := httpserver.GinRoutes{IRoutes: router}

	authHandler.Routes(routes, sameOriginJSON)
	terminal.Routes(routes, ctx, origin, service, authHandler.RequireUser, sameOriginJSON, authHandler.SessionUser, logger)
	transfer := sessiontransfer.New(service, logger)
	routes.Handle("GET "+sessiontransfer.LivePath, authHandler.RequireUser(transfer.Live(ctx, origin, authHandler.SessionUser, service)))
	routes.Handle("GET "+sessiontransfer.AttachmentPath, authHandler.RequireUser(sessiontransfer.Attachment(service, logger)))

	api := router.Group(rest.Prefix, authHandler.RequireGinUser)
	rest.Register(api, service, app, logger, config)
	return router
}

func allowedHost(next http.Handler, configuredHost func() string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = strings.Trim(r.Host, "[]")
		}
		if !isLoopback(host) && !strings.EqualFold(r.Host, configuredHost()) {
			http.Error(w, "Request host is unavailable.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func sameOriginJSON(next http.Handler) http.Handler {
	protected := http.NewCrossOriginProtection().Handler(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || contentType != "application/json" {
			http.Error(w, "An application/json body is required.", http.StatusUnsupportedMediaType)
			return
		}
		protected.ServeHTTP(w, r)
	})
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

func closeTerminals(shutdown context.Context, service *run.Service, logger *slog.Logger) error {
	err := service.CloseTerminals(shutdown)
	if err != nil {
		logger.Warn("waiting for workspace terminals before closing resources", "error", err)
		_ = service.CloseTerminals(context.WithoutCancel(shutdown))
		return fmt.Errorf("close workspace terminals: %w", err)
	}
	return nil
}

func closeWorkers(shutdown context.Context, workerDone chan struct{}, logger *slog.Logger) error {
	err := waitForWorker(shutdown, workerDone)
	if err != nil {
		logger.Warn("waiting for agent workers before closing resources", "error", err)
		<-workerDone
	}
	return err
}

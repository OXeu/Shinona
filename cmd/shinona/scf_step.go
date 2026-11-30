package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/OXeu/shinona/internal/run"
)

func runSCFStep(ctx context.Context, logger *slog.Logger, environment environment) error {
	endpoint, err := scfRuntimeOrigin(environment)
	if err != nil {
		return err
	}
	steps, err := configuredSteps(environment, roleStep)
	if err != nil {
		return err
	}
	dispatcher, err := configuredSCFDispatcher(environment)
	if err != nil {
		return err
	}

	client := &http.Client{
		// SCF leaves the next-invocation request open while the worker is idle.
		Transport: &http.Transport{
			DialContext:     (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			IdleConnTimeout: 90 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	runtimeAPI := scfRuntimeClient{endpoint: endpoint, client: client}
	return withStepRunner(ctx, logger, environment, steps, func(runner run.StepRunner) error {
		runner.Dispatcher = dispatcher
		return runtimeAPI.serve(ctx, logger, runner, steps.budgetPinned)
	})
}

func runHeadlessSteps(ctx context.Context, logger *slog.Logger, environment environment, steps stepSettings) error {
	parallelism, err := environment.boundedInt("SHINONA_AGENT_WORKERS", run.DefaultWorkerConcurrency, 1, 64)
	if err != nil {
		return err
	}
	return withStepRunner(ctx, logger, environment, steps, func(runner run.StepRunner) error {
		workers := run.NewLocalStepDispatcher(ctx, runner, parallelism)
		defer workers.Close()
		logger.Info("shinona step workers ready", "workers", parallelism)
		<-ctx.Done()
		return nil
	})
}

func withStepRunner(ctx context.Context, logger *slog.Logger, environment environment, steps stepSettings,
	work func(run.StepRunner) error,
) error {
	workspace, err := workspaceTimeouts(environment)
	if err != nil {
		return err
	}
	app, err := openApplicationRuntime(ctx, logger, environment, workspace.Cleanup)
	if err != nil {
		return err
	}
	defer app.close(logger)

	return work(run.StepRunner{
		Stores: app.database.RunStores(), Resolve: app.ResolveForAccount, Controls: &run.Controls{},
		Workspace: workspace, LeaseOwner: workerLeaseOwner(environment), LeaseTTL: steps.leaseTTL,
		StepBudget: steps.budget, Logger: logger,
	})
}

func workerLeaseOwner(e environment) string {
	for _, key := range []string{"SCF_INSTANCE_ID", "HOSTNAME"} {
		if id := strings.TrimSpace(e.value(key, "")); id != "" && len(id) <= maxLeaseIDLen {
			return id + ":"
		}
	}
	return uuid.NewString() + ":"
}

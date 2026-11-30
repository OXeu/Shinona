package run

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"runtime/debug"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OXeu/shinona/internal/sandbox"
)

const (
	completionWriteTimeout   = 10 * time.Second
	queueInterval            = 5 * time.Second
	DefaultWorkerConcurrency = 64
	FailureInterrupted       = "interrupted"
)

var errWorkspaceSetup = errors.New("could not prepare the sandbox")
var errClaimedProjectChanged = errors.New("the conversation moved after this turn was claimed")

// Worker dispatches a bounded number of turns. Claims preserve ordering within
// each session. Sessions run at the same time, including sessions of one project.
type Worker struct {
	repo        WorkerRepository
	projects    ProjectSandboxRepository
	resolve     ResolveTarget
	logger      *slog.Logger
	controls    *Controls
	parallelism int
	workspace   WorkspaceTimeouts
}

type workerEvent uint8

const (
	executionFinished workerEvent = iota
	completionFinished
)

func NewWorker(repo WorkerRepository, projects ProjectSandboxRepository, resolve ResolveTarget, logger *slog.Logger,
	controls *Controls, parallelism int, workspace WorkspaceTimeouts,
) *Worker {
	return &Worker{
		repo: repo, projects: projects, resolve: resolve, logger: logger,
		controls: controls, parallelism: max(1, parallelism), workspace: workspace,
	}
}

func (w *Worker) Serve(ctx context.Context) {
	if steps, ok := w.repo.(StepStore); ok {
		steering, _ := w.repo.(SteeringRepository)
		control, _ := w.repo.(RunControlRepository)
		dispatcher := NewLocalStepDispatcher(ctx, StepRunner{
			Stores:   ServiceStores{Steps: steps, Steering: steering, RunControl: control, Execution: w.repo},
			Projects: w.projects, Resolve: w.resolve, Controls: w.controls, Workspace: w.workspace, Logger: w.logger,
		}, w.parallelism)
		<-ctx.Done()
		dispatcher.Close()
		return
	}
	w.serveLegacy(ctx)
}

func (w *Worker) serveLegacy(ctx context.Context) {
	ticker := time.NewTicker(queueInterval)
	defer ticker.Stop()
	// Cleanup and completion writes have separate shutdown budgets.
	detached := context.WithoutCancel(ctx)
	cleanups, cancelCleanups := withShutdownGrace(ctx, detached, w.workspace.Cleanup)
	defer cancelCleanups()
	completions, cancelCompletions := withShutdownGrace(ctx, detached, w.workspace.WorkerShutdownTimeout())
	defer cancelCompletions()
	wake := w.controls.queueWake()
	// Allow one pending completion per execution slot. A slow write can then
	// block its session without immediately consuming a model slot.
	maxOutstanding := 2 * w.parallelism
	updates := make(chan workerEvent, 2*maxOutstanding)
	executing, outstanding := 0, 0
	defer func() {
		// Completion still writes to the repository after cancellation.
		for outstanding != 0 {
			if <-updates == completionFinished {
				outstanding--
			}
		}
	}()

	claimNeeded := true
	for ctx.Err() == nil {
		if claimNeeded && executing < w.parallelism && outstanding < maxOutstanding {
			item := w.claimTurn(ctx, wake)
			claimNeeded = item != nil
			if item != nil {
				executing++
				outstanding++
				go func() {
					defer func() { updates <- completionFinished }()
					w.execute(ctx, cleanups, completions, item, func() { updates <- executionFinished })
				}()
				continue
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			claimNeeded = true
		case <-wake:
			claimNeeded = true
		case event := <-updates:
			if event == executionFinished {
				// The session stays blocked until its completion is durable.
				executing--
			} else {
				outstanding--
				claimNeeded = true
			}
		}
	}
}

func (w *Worker) claimTurn(ctx context.Context, wake <-chan struct{}) *activeTurn {
	// Any wake already queued is covered by this claim.
	select {
	case <-wake:
	default:
	}
	item, err := w.controls.claim(ctx, w.repo)
	if err != nil && ctx.Err() == nil {
		w.logger.Error("claim queued run", "error", err)
	}
	return item
}

// WorkerShutdownTimeout bounds the worker's workspace cleanup and completion writes.
func (limits WorkspaceTimeouts) WorkerShutdownTimeout() time.Duration {
	return limits.Cleanup + completionWriteTimeout
}

// withShutdownGrace starts a grace period at shutdown or at registration if
// shutdown has already begun. The parent can impose an earlier cutoff.
func withShutdownGrace(lifetime, parent context.Context, grace time.Duration) (context.Context, func()) {
	if lifetime.Err() != nil {
		return context.WithTimeout(parent, grace)
	}
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(lifetime, func() {
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancel()
		case <-ctx.Done():
		}
	})
	return ctx, func() {
		stop()
		cancel()
	}
}

func (w *Worker) execute(ctx, cleanups, completions context.Context, active *activeTurn, releaseExecution func()) {
	defer active.cancel()
	item := active.item
	if steering, ok := w.repo.(SteeringRepository); ok {
		active.useStoredSteering(steering, w.logger)
	}
	result, err := w.runSafely(cleanups, active)

	stopping := w.controls.beginCompletion(active)
	unstarted := errors.Is(err, errClaimedProjectChanged)
	status := Succeeded
	switch {
	case stopping || unstarted:
		status = Stopped
	case err != nil:
		details := failureDetails(err)
		w.logger.Error("execute run", "run_id", item.ID, "error", details)
		status = Failed
		reason := turnFailureReason(active.ctx, err)
		if errors.Is(ctx.Err(), context.Canceled) && errors.Is(err, context.Canceled) {
			reason = FailureInterrupted
		}
		result.Parts = append(result.Parts, TurnPart{Kind: "failure", Text: reason, Output: details})
	}

	finished := time.Now().UTC()
	releaseExecution()
	steeringCtx, cancelSteering := context.WithTimeout(cleanups, w.workspace.Cleanup)
	steering := active.steering.close(steeringCtx)
	cancelSteering()
	w.complete(ctx, completions, active, Completion{
		Result: result, Steering: steering, Status: status, UpdatedAt: finished, Unstarted: unstarted,
	})
}

func (w *Worker) complete(ctx, completions context.Context, active *activeTurn, completion Completion) {
	completions, stop := withShutdownGrace(ctx, completions, completionWriteTimeout)
	defer stop()
	item := active.item
	for completions.Err() == nil {
		saveCtx, cancel := context.WithTimeout(completions, completionWriteTimeout)
		err := w.repo.Complete(saveCtx, item.ID, completion)
		cancel()
		if err == nil || errors.Is(err, ErrNotRunning) {
			w.controls.unregister(active)
			return
		}
		w.logger.Error("persist run completion", "run_id", item.ID, "error", err)
		retry := time.NewTimer(time.Second)
		select {
		case <-completions.Done():
			retry.Stop()
			return
		case <-retry.C:
		}
	}
}

func (w *Worker) runSafely(cleanup context.Context, active *activeTurn) (result Result, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			w.logger.Error("panic in agent turn", "run_id", active.item.ID, "stack", string(debug.Stack()))
			err = errors.New("agent turn failed unexpectedly")
		}
	}()
	return w.run(active.ctx, cleanup, active)
}

var diagnosticCredentials = regexp.MustCompile(
	`(?i)(\b(?:api[ _-]?key|client[ _-]?secret|access[ _-]?token|refresh[ _-]?token|authorization)\b` +
		`["']?\s*[:=]\s*["']?(?:(?:bearer|basic)[ \t]+)?|\b(?:bearer|basic)[ \t]+)[^\s"',;&}\]]+`,
)

func failureDetails(err error) string {
	const limit = 4096
	details := strings.ToValidUTF8(strings.TrimSpace(diagnosticCredentials.ReplaceAllString(err.Error(), "${1}[redacted]")), "�")
	if len(details) > limit {
		end := limit
		for !utf8.RuneStart(details[end]) {
			end--
		}
		details = details[:end] + "…"
	}
	return details
}

func turnFailureReason(ctx context.Context, err error) string {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, ErrModelIdle):
		return "model_idle"
	case errors.Is(err, ErrModelResponse), errors.Is(err, ErrModelConfig):
		return "model"
	case errors.Is(err, errWorkspaceSetup), errors.Is(err, ErrPolicy):
		return "sandbox"
	default:
		return ""
	}
}

func (w *Worker) run(ctx, cleanup context.Context, active *activeTurn) (Result, error) {
	execution := turnWorkspace{repo: w.repo, projects: w.projects, resolve: w.resolve, controls: w.controls,
		limits: w.workspace, logger: w.logger}
	return execution.run(ctx, cleanup, active, func(agent Agent, ws sandbox.Workspace, item Run, history []Exchange, _ bool) (Result, error) {
		return agent.Run(ctx, w.turnInput(active, item, history), ws)
	})
}

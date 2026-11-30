package run

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

const (
	defaultStepLease    = 45 * time.Second
	stepDispatchTimeout = 10 * time.Second
)

// StepRunner claims and executes one durable step per event.
type StepRunner struct {
	Stores     ServiceStores
	Projects   ProjectSandboxRepository
	Resolve    ResolveTarget
	Controls   *Controls
	Dispatcher StepDispatcher
	Workspace  WorkspaceTimeouts
	LeaseOwner string
	LeaseTTL   time.Duration
	StepBudget time.Duration
	Logger     *slog.Logger
}

func (r *StepRunner) log() *slog.Logger {
	if r.Logger != nil {
		return r.Logger
	}
	return slog.Default()
}

func (r *StepRunner) ExecuteStep(ctx context.Context, runID string) error {
	ttl := r.LeaseTTL
	if ttl <= 0 {
		ttl = defaultStepLease
	}
	// Each claim gets a fresh token, even when the same instance reclaims it.
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	holder := r.LeaseOwner + hex.EncodeToString(nonce[:])
	// The durable RUNNING row is the shared project claim. Exclusive
	// ProjectLocks for sandbox changes conflict with that row.
	item, err := r.Stores.Steps.ClaimStep(ctx, runID, holder, time.Now().UTC(), ttl)
	if err != nil || item == nil {
		return err
	}

	controls := r.Controls
	if controls == nil {
		controls = &Controls{}
	}
	step := newStepCancellation(ctx)
	defer step.cancel(nil)
	active := controls.register(*item, step.ctx, step.stop)
	defer controls.unregister(active)
	stopWatch := r.watchStep(ctx, step, *item, holder, ttl)
	defer stopWatch()
	result, runErr := r.executeClaimed(ctx, controls, active, step, holder)
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), completionWriteTimeout)
	defer cancel()
	if r.stopRequested(saveCtx, item.ID) || controls.beginCompletion(active) || step.stopped() {
		result.Outcome = StepStopped
	} else if step.yielded() && result.Outcome != StepDone {
		result.Outcome = StepYielded
	}
	// A newly dispatched step may register as soon as the lease is released.
	controls.unregister(active)
	return r.finishStep(context.WithoutCancel(ctx), saveCtx, *item, holder, result, runErr, active)
}

func (r *StepRunner) executeClaimed(parent context.Context, controls *Controls, active *activeTurn,
	step *stepCancellation, holder string,
) (result StepResult, err error) {
	result = StepResult{Outcome: StepFailed, StepIndex: active.item.StepIndex, Checkpoint: active.item.Checkpoint}
	if result.Checkpoint != nil {
		result.Result = result.Checkpoint.Result()
	}
	defer func() {
		if recover() != nil {
			r.log().Error("panic in agent step", "run_id", active.item.ID, "stack", string(debug.Stack()))
			err = errors.New("agent turn failed unexpectedly")
		}
	}()
	projects := r.Projects
	if projects == nil {
		projects = r.Stores.Projects
	}
	limits := r.Workspace
	if limits == (WorkspaceTimeouts{}) {
		limits = DefaultWorkspaceTimeouts()
	}
	repo := r.Stores.Execution
	if repo == nil {
		repo, _ = r.Stores.Steps.(ExecutionRepository)
	}
	if repo == nil {
		repo, _ = r.Stores.Turns.(ExecutionRepository)
	}
	execution := turnWorkspace{repo: repo, projects: projects, resolve: r.Resolve, controls: controls, limits: limits, logger: r.log()}
	detached := context.WithoutCancel(parent)
	_, err = execution.run(step.ctx, detached, active,
		func(agent Agent, ws sandbox.Workspace, item Run, history []Exchange, retained bool) (Result, error) {
			input := r.stepInput(controls, active, step, holder, item, history)
			if resumable, ok := agent.(StepAgent); ok && retained {
				stopBudget := step.startBudget(r.StepBudget)
				defer stopBudget()
				result, err = resumable.RunStep(step.ctx, input, ws)
				return result.Result, err
			}
			// A fresh, non-project workspace may be destroyed on Close.
			// Keep its full turn in one acquisition.
			if item.Checkpoint != nil && !retained {
				return Result{}, errWorkspaceSetup
			}
			if r.Stores.Steering != nil {
				active.useStoredSteering(r.Stores.Steering, r.log())
			}
			result.Result, err = agent.Run(step.ctx, input, ws)
			if err == nil {
				result.Outcome = StepDone
			}
			return result.Result, err
		})
	return result, err
}

func (r *StepRunner) finishStep(dispatchCtx, ctx context.Context, item Run, holder string, result StepResult,
	runErr error, active *activeTurn,
) error {
	if result.Outcome == StepContinue || result.Outcome == StepYielded {
		return r.yieldStep(dispatchCtx, ctx, item, holder, result, active)
	}
	return r.completeStep(dispatchCtx, ctx, item, holder, result, runErr, active)
}

func (r *StepRunner) yieldStep(dispatchCtx, ctx context.Context, item Run, holder string, result StepResult, active *activeTurn) error {
	if result.Checkpoint != nil {
		if err := r.Stores.Steps.SaveStepCheckpoint(ctx, item.ID, holder, *result.Checkpoint); err != nil {
			return ignoreLostStep(err)
		}
	}
	err := r.Stores.Steps.YieldStep(ctx, item.ID, holder, max(item.StepIndex, result.StepIndex))
	if errors.Is(err, ErrNotRunning) && r.stopRequested(ctx, item.ID) {
		result.Outcome = StepStopped
		if result.Checkpoint != nil {
			result.Result = result.Checkpoint.Result()
		}
		return r.completeStep(dispatchCtx, ctx, item, holder, result, nil, active)
	}
	if err != nil {
		return ignoreLostStep(err)
	}
	return r.dispatch(dispatchCtx, item.ID)
}

func (r *StepRunner) completeStep(dispatchCtx, ctx context.Context, item Run, holder string, result StepResult,
	runErr error, active *activeTurn,
) error {
	completion := Completion{Result: result.Result, UpdatedAt: time.Now().UTC(), Status: Succeeded}
	switch {
	case result.Outcome == StepStopped || errors.Is(runErr, errClaimedProjectChanged):
		completion.Status = Stopped
		completion.Unstarted = errors.Is(runErr, errClaimedProjectChanged)
		if result.Checkpoint != nil && len(completion.AgentMessages) == 0 {
			completion.Result = result.Checkpoint.Result()
		}
	case result.Outcome == StepFailed || runErr != nil:
		completion.Status = Failed
		if runErr == nil {
			runErr = ErrModelResponse
		}
		details := failureDetails(runErr)
		r.log().Error("execute run step", "run_id", item.ID, "error", details)
		completion.Parts = append(completion.Parts, TurnPart{
			Kind: "failure", Text: turnFailureReason(active.ctx, runErr), Output: details,
		})
	default:
		completion.AwaitSteering = r.Stores.Steering != nil && active.steering.drainDB == nil
	}
	if r.Stores.Steering == nil {
		completion.Steering = active.steering.close(ctx)
	}
	err := r.Stores.Steps.CompleteStep(ctx, item.ID, holder, completion)
	if errors.Is(err, ErrPendingSteering) {
		return r.yieldStep(dispatchCtx, ctx, item, holder, result, active)
	}
	if err != nil {
		return ignoreLostStep(err)
	}
	next, err := r.Stores.Steps.NextEligibleRun(ctx, item.OwnerID, item.SessionID)
	if err != nil || next == nil {
		return err
	}
	return r.dispatch(dispatchCtx, next.ID)
}

func ignoreLostStep(err error) error {
	if errors.Is(err, ErrNotRunning) {
		return nil
	}
	return err
}

func (r *StepRunner) dispatch(ctx context.Context, id string) error {
	if r.Dispatcher == nil || ctx.Err() != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, stepDispatchTimeout)
	defer cancel()
	return r.Dispatcher.DispatchStep(ctx, StepEvent{RunID: id})
}

func (r *StepRunner) SweepAndDispatch(ctx context.Context, limit int) error {
	if limit <= 0 {
		return nil
	}
	now := time.Now().UTC()
	reclaimed, err := r.Stores.Steps.SweepExpiredLeases(ctx, now, limit)
	if err != nil {
		return err
	}
	eligible, err := r.Stores.Steps.ListEligibleRuns(ctx, now, limit)
	seen := make(map[string]bool, len(reclaimed))
	for _, batch := range [][]Run{reclaimed, eligible} {
		for _, item := range batch {
			if !seen[item.ID] {
				seen[item.ID] = true
				err = errors.Join(err, r.dispatch(ctx, item.ID))
			}
		}
	}
	return err
}

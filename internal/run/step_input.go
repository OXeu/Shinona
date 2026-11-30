package run

import (
	"context"
	"errors"
	"time"
)

type steeringCheckpointer interface {
	CheckpointSteering(ctx context.Context, id, holder string, build func([]string) (StepCheckpoint, error)) error
}

func (r *StepRunner) stepInput(controls *Controls, active *activeTurn, step *stepCancellation, holder string,
	item Run, history []Exchange,
) Input {
	checkpoint := item.Checkpoint
	if checkpoint == nil && item.StepIndex > 0 {
		checkpoint = &StepCheckpoint{StepIndex: item.StepIndex}
	}
	input := Input{
		RunID: item.ID, OwnerID: item.OwnerID, SessionID: item.SessionID, Prompt: item.Prompt,
		History: history, Payload: item.Payload, Steering: &active.steering,
		Checkpoint: checkpoint, IsYieldCancel: func() bool {
			if !step.yielded() {
				return false
			}
			// A remote stop can arrive just before a budget or shutdown
			// cancellation. Give the durable tool the same stop precedence.
			if r.stopRequested(context.WithoutCancel(step.ctx), item.ID) {
				step.stop()
			}
			return !step.stopped()
		},
		SaveCheckpoint: func(ctx context.Context, checkpoint StepCheckpoint) error {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), completionWriteTimeout)
			defer cancel()
			err := r.Stores.Steps.SaveStepCheckpoint(ctx, item.ID, holder, checkpoint)
			if errors.Is(err, ErrNotRunning) {
				step.cancel(errStepYield)
			}
			return err
		},
	}
	input.ReportParts = func(offset int, parts []TurnPart) {
		if controls.reportParts(active, offset, parts) {
			r.writeProgress(controls, active, holder)
		}
	}
	input.ReportContext = func(usage ContextUsage) {
		if controls.reportContext(active, usage) {
			r.writeProgress(controls, active, holder)
		}
	}
	input.FinalizeParts = func(count int) { controls.finalizeParts(active, count) }
	input.OnProgress = func(parts []TurnPart, usage ContextUsage) {
		controls.reportParts(active, 0, parts)
		controls.reportContext(active, usage)
		r.writeProgress(controls, active, holder)
	}
	input.DrainSteering = func(ctx context.Context) ([]string, error) {
		if r.Stores.Steering == nil {
			return active.steering.Drain(), nil
		}
		ctx, cancel := context.WithTimeout(ctx, completionWriteTimeout)
		defer cancel()
		if repo, ok := r.Stores.Steering.(leasedSteeringDrainer); ok {
			return repo.DrainLeasedSteering(ctx, item.ID, holder)
		}
		return r.Stores.Steering.DrainSteering(ctx, item.ID)
	}
	if repo, ok := r.Stores.Steering.(steeringCheckpointer); ok {
		input.CheckpointSteering = func(ctx context.Context, build func([]string) (StepCheckpoint, error)) error {
			ctx, cancel := context.WithTimeout(ctx, completionWriteTimeout)
			defer cancel()
			return repo.CheckpointSteering(ctx, item.ID, holder, build)
		}
	}
	return input
}

func (r *StepRunner) writeProgress(controls *Controls, active *activeTurn, holder string) {
	active.progressWrite.Lock()
	defer active.progressWrite.Unlock()
	controls.mu.Lock()
	progress := active.progress(controls.instance())
	controls.mu.Unlock()
	ctx, cancel := context.WithTimeout(active.ctx, min(completionWriteTimeout, time.Second))
	defer cancel()
	err := r.Stores.Steps.SaveLiveProgress(ctx, active.item.ID, holder, progress.Parts, progress.Context)
	if err != nil && ctx.Err() == nil && !errors.Is(err, ErrNotRunning) {
		r.log().Warn("save step progress", "run_id", active.item.ID, "error", err)
	}
}

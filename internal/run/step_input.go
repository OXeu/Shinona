package run

import (
	"context"
	"errors"
	"sync"
	"time"
)

func (r *StepRunner) stepInput(step *stepCancellation, holder string,
	item Run, history []Exchange,
) Input {
	checkpoint := item.Checkpoint
	if checkpoint == nil && item.StepIndex > 0 {
		checkpoint = &StepCheckpoint{StepIndex: item.StepIndex}
	}
	input := Input{
		RunID: item.ID, OwnerID: item.OwnerID, SessionID: item.SessionID, Prompt: item.Prompt,
		History: history, Payload: item.Payload, Artifacts: r.Stores.Artifacts,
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
	var progressWrite sync.Mutex
	input.OnProgress = func(parts []TurnPart, usage ContextUsage) {
		progressWrite.Lock()
		defer progressWrite.Unlock()
		ctx, cancel := context.WithTimeout(step.ctx, time.Second)
		defer cancel()
		err := r.Stores.Steps.SaveLiveProgress(ctx, item.ID, holder, parts, usage)
		if err != nil && ctx.Err() == nil && !errors.Is(err, ErrNotRunning) {
			r.log().Warn("save step progress", "run_id", item.ID, "error", err)
		}
	}
	input.DrainSteering = func(ctx context.Context) ([]string, error) {
		ctx, cancel := context.WithTimeout(ctx, completionWriteTimeout)
		defer cancel()
		return r.Stores.Steering.DrainLeasedSteering(ctx, item.ID, holder)
	}
	input.CheckpointSteering = func(ctx context.Context, build func([]string) (StepCheckpoint, error)) error {
		ctx, cancel := context.WithTimeout(ctx, completionWriteTimeout)
		defer cancel()
		return r.Stores.Steering.CheckpointSteering(ctx, item.ID, holder, build)
	}
	return input
}

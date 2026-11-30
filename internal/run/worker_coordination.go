package run

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

const (
	workerLeaseTTL = 30 * time.Second
	workerStopPoll = 500 * time.Millisecond
)

type leasedSteeringDrainer interface {
	DrainLeasedSteering(ctx context.Context, runID, leaseOwner string) ([]string, error)
}

func (a *activeTurn) useStoredSteering(repo SteeringRepository, logger *slog.Logger) {
	a.steering.ctx = a.ctx
	a.steering.drainDB = func(ctx context.Context) []string {
		ctx, cancel := context.WithTimeout(ctx, completionWriteTimeout)
		defer cancel()
		drain := repo.DrainSteering
		if leased, ok := repo.(leasedSteeringDrainer); ok && a.item.LeaseOwner != "" {
			drain = func(ctx context.Context, id string) ([]string, error) {
				return leased.DrainLeasedSteering(ctx, id, a.item.LeaseOwner)
			}
		}
		messages, err := drain(ctx, a.item.ID)
		if err != nil && ctx.Err() == nil && !errors.Is(err, ErrNotRunning) {
			logger.Warn("drain run steering", "run_id", a.item.ID, "error", err)
		}
		return messages
	}
}

func (w *Worker) sweepLeases(ctx context.Context) {
	if steps, ok := w.repo.(StepStore); ok {
		_, err := steps.SweepExpiredLeases(ctx, time.Now().UTC(), w.parallelism)
		if err != nil && ctx.Err() == nil {
			w.logger.Warn("sweep expired run leases", "error", err)
		}
	}
}

func (w *Worker) monitorLease(ctx context.Context, active *activeTurn) func() {
	steps, ok := w.repo.(StepStore)
	if !ok || active.item.LeaseExpiresAt == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.watchRun(ctx, active, steps)
	}()
	return func() {
		cancel()
		<-done
	}
}

func (w *Worker) watchRun(ctx context.Context, active *activeTurn, steps StepStore) {
	item := active.item
	expires := *item.LeaseExpiresAt
	renewAfter := expires.Add(-2 * workerLeaseTTL / 3)
	control, _ := w.repo.(RunControlRepository)
	ticker := time.NewTicker(workerStopPoll)
	defer ticker.Stop()
	for ctx.Err() == nil {
		now := time.Now().UTC()
		if !now.Before(renewAfter) {
			var owned bool
			owned, expires = w.renewRun(ctx, steps, item, now, expires)
			if !owned {
				active.cancel()
				return
			}
			renewAfter = expires.Add(-2 * workerLeaseTTL / 3)
		}
		if control != nil && active.ctx.Err() == nil {
			w.checkRemoteStop(ctx, control, active)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) renewRun(ctx context.Context, steps StepStore, item Run, now, expires time.Time) (bool, time.Time) {
	writeCtx, cancel := context.WithDeadline(ctx, expires)
	defer cancel()
	next := now.Add(workerLeaseTTL)
	owned, err := steps.RenewLease(writeCtx, item.ID, item.LeaseOwner, next)
	if err == nil {
		return owned, next
	}
	if ctx.Err() == nil {
		w.logger.Warn("renew run lease", "run_id", item.ID, "error", err)
	}
	return time.Now().Before(expires), expires
}

func (w *Worker) checkRemoteStop(ctx context.Context, control RunControlRepository, active *activeTurn) {
	ctx, cancel := context.WithTimeout(ctx, workerStopPoll)
	defer cancel()
	stop, err := control.StopRequested(ctx, active.item.ID)
	if stop {
		w.controls.mu.Lock()
		if w.controls.active[active.key()] == active {
			active.stop()
		}
		w.controls.mu.Unlock()
	}
	if err != nil && ctx.Err() == nil {
		w.logger.Warn("check run stop request", "run_id", active.item.ID, "error", err)
	}
}

func (w *Worker) saveLiveProgress(active *activeTurn) {
	steps, ok := w.repo.(StepStore)
	if !ok || active.item.LeaseOwner == "" {
		return
	}
	active.progressWrite.Lock()
	defer active.progressWrite.Unlock()
	w.controls.mu.Lock()
	progress := active.progress(w.controls.instance())
	w.controls.mu.Unlock()

	ctx, cancel := context.WithTimeout(active.ctx, completionWriteTimeout)
	defer cancel()
	if err := steps.SaveLiveProgress(ctx, active.item.ID, active.item.LeaseOwner, progress.Parts, progress.Context); err != nil &&
		ctx.Err() == nil && !errors.Is(err, ErrNotRunning) {
		w.logger.Warn("save live run progress", "run_id", active.item.ID, "error", err)
	}
}

func (w *Worker) persistCompletion(ctx context.Context, item Run, completion Completion) error {
	if steps, ok := w.repo.(StepStore); ok && item.LeaseOwner != "" {
		return steps.CompleteStep(ctx, item.ID, item.LeaseOwner, completion)
	}
	return w.repo.Complete(ctx, item.ID, completion)
}

func (w *Worker) turnInput(active *activeTurn, item Run, history []Exchange) Input {
	return Input{
		OwnerID: item.OwnerID, SessionID: item.SessionID, Prompt: item.Prompt,
		History: history, Payload: item.Payload, Steering: &active.steering,
		ReportParts: func(offset int, parts []TurnPart) {
			if w.controls.reportParts(active, offset, parts) {
				w.saveLiveProgress(active)
			}
		},
		FinalizeParts: func(count int) { w.controls.finalizeParts(active, count) },
		ReportContext: func(usage ContextUsage) {
			if w.controls.reportContext(active, usage) {
				w.saveLiveProgress(active)
			}
		},
	}
}

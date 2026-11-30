package run

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

const workerStopPoll = 500 * time.Millisecond

var errStepYield = errors.New("step yielded")
var errStepStop = errors.New("step stopped")

type stepCancellation struct {
	ctx           context.Context
	cancel        context.CancelCauseFunc
	parent        context.Context
	stopRequested atomic.Bool
}

func newStepCancellation(parent context.Context) *stepCancellation {
	ctx, cancel := context.WithCancelCause(context.WithoutCancel(parent))
	return &stepCancellation{ctx: ctx, cancel: cancel, parent: parent}
}

func (s *stepCancellation) stop() {
	s.stopRequested.Store(true)
	s.cancel(errStepStop)
}

func (s *stepCancellation) yielded() bool {
	return !s.stopped() && (s.parent.Err() != nil || errors.Is(context.Cause(s.ctx), errStepYield))
}

func (s *stepCancellation) stopped() bool {
	return s.stopRequested.Load()
}

func (s *stepCancellation) startBudget(budget time.Duration) func() {
	if budget <= 0 {
		return func() {}
	}
	timer := time.AfterFunc(budget, func() { s.cancel(errStepYield) })
	return func() { timer.Stop() }
}

func (r *StepRunner) stopRequested(ctx context.Context, id string) bool {
	if r.Stores.RunControl == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, workerStopPoll)
	defer cancel()
	stopped, err := r.Stores.RunControl.StopRequested(ctx, id)
	if err != nil && ctx.Err() == nil {
		r.log().Warn("check step stop request", "run_id", id, "error", err)
	}
	return stopped
}

func (r *StepRunner) watchStep(parent context.Context, step *stepCancellation, item Run, holder string, ttl time.Duration) func() {
	stopParent := context.AfterFunc(parent, func() { step.cancel(errStepYield) })
	if parent.Err() != nil {
		step.cancel(errStepYield)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	var watchers sync.WaitGroup
	watchers.Go(func() { r.watchStepLease(ctx, step, item, holder, ttl) })
	if r.Stores.RunControl != nil {
		watchers.Go(func() { r.watchStepStop(ctx, step, item.ID) })
	}
	return func() {
		stopParent()
		cancel()
		watchers.Wait()
	}
}

func (r *StepRunner) watchStepStop(ctx context.Context, step *stepCancellation, id string) {
	stop := time.NewTicker(workerStopPoll)
	defer stop.Stop()
	for {
		if r.stopRequested(ctx, id) {
			step.stop()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-stop.C:
		}
	}
}

func (r *StepRunner) watchStepLease(ctx context.Context, step *stepCancellation, item Run, holder string, ttl time.Duration) {
	expires := time.Now().Add(ttl)
	if item.LeaseExpiresAt != nil {
		expires = *item.LeaseExpiresAt
	}
	renew := time.NewTicker(max(time.Nanosecond, ttl/3))
	defer renew.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-renew.C:
			next, owned := r.renewStep(ctx, item.ID, holder, expires, ttl)
			if !owned {
				step.cancel(errStepYield)
				return
			}
			expires = next
		}
	}
}

func (r *StepRunner) renewStep(ctx context.Context, id, holder string, expires time.Time, ttl time.Duration) (time.Time, bool) {
	write, cancel := context.WithDeadline(ctx, expires)
	defer cancel()
	next := time.Now().UTC().Add(ttl)
	ok, err := r.Stores.Steps.RenewLease(write, id, holder, next)
	if err == nil {
		return next, ok
	}
	if ctx.Err() == nil {
		r.log().Warn("renew step lease", "run_id", id, "error", err)
	}
	return expires, time.Now().Before(expires)
}

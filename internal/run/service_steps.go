package run

import (
	"context"
	"time"

	"github.com/OXeu/shinona/internal/timing"
)

const (
	lazyStepSweepInterval = 15 * time.Second
	lazyStepSweepTimeout  = 10 * time.Second
)

func (s *Service) dispatchStep(ctx context.Context, id string) {
	if s.stores.Dispatcher == nil {
		s.controls.wakeQueue()
		return
	}
	dispatch, cancel := context.WithTimeout(context.WithoutCancel(ctx), stepDispatchTimeout)
	defer cancel()
	if err := s.stores.Dispatcher.DispatchStep(dispatch, StepEvent{RunID: id}); err != nil {
		s.log().Warn("dispatch queued turn", "run_id", id, "error", err)
	}
}

func (s *Service) dispatchEligible(ctx context.Context, owner, session string) {
	if s.stores.Dispatcher == nil {
		s.controls.wakeQueue()
		return
	}
	if s.stores.Steps == nil {
		return
	}
	next, err := s.stores.Steps.NextEligibleRun(ctx, owner, session)
	if err != nil {
		s.log().Warn("find next turn", "session", session, "error", err)
	} else if next != nil {
		s.dispatchStep(ctx, next.ID)
	}
}

func (s *Service) sweepSteps(ctx context.Context) {
	if s.stores.Steps == nil || s.stores.Dispatcher == nil {
		return
	}
	s.stepSweepMu.Lock()
	defer s.stepSweepMu.Unlock()
	now := time.Now().UnixNano()
	if s.stepSweepsClosed || now-s.lastStepSweep < int64(lazyStepSweepInterval) {
		return
	}
	s.lastStepSweep = now
	s.stepSweeps.Go(func() {
		ctx, cancel := context.WithTimeout(timing.WithoutRecorder(context.WithoutCancel(ctx)), lazyStepSweepTimeout)
		defer cancel()
		runner := StepRunner{Stores: s.stores, Dispatcher: s.stores.Dispatcher, Logger: s.log()}
		if err := runner.SweepAndDispatch(ctx, DefaultWorkerConcurrency); err != nil {
			s.log().Warn("sweep turn steps", "error", err)
		}
	})
}

// CloseStepSweeps prevents new lazy sweeps and waits for active ones to finish.
func (s *Service) CloseStepSweeps() {
	s.stepSweepMu.Lock()
	s.stepSweepsClosed = true
	s.stepSweepMu.Unlock()
	s.stepSweeps.Wait()
}

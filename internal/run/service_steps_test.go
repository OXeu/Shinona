package run

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OXeu/shinona/internal/timing"
)

type timedStepSweep struct {
	StepStore
	calls int
}

func (s *timedStepSweep) SweepExpiredLeases(ctx context.Context, _ time.Time, _ int) ([]Run, error) {
	timing.Start(ctx, "fixture_db")()
	s.calls++
	return nil, nil
}

func (s *timedStepSweep) ListEligibleRuns(ctx context.Context, _ time.Time, _ int) ([]Run, error) {
	timing.Start(ctx, "fixture_db")()
	s.calls++
	return nil, nil
}

func TestStepSweepDoesNotRecordRequestTimings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, recorder := timing.WithRecorder(t.Context())
		store := &timedStepSweep{}
		service := Service{stores: ServiceStores{Steps: store, Dispatcher: recordStep(func(context.Context, StepEvent) error {
			return nil
		})}}
		service.sweepSteps(ctx)
		synctest.Wait()
		if store.calls != 2 || len(recorder.Metrics()) != 0 {
			t.Fatalf("sweep ran %d store calls and recorded %+v on the request", store.calls, recorder.Metrics())
		}
	})
}

type blockingStepSweep struct {
	timedStepSweep
	started chan struct{}
	release chan struct{}
}

func (s *blockingStepSweep) SweepExpiredLeases(ctx context.Context, now time.Time, limit int) ([]Run, error) {
	s.started <- struct{}{}
	<-s.release
	return s.timedStepSweep.SweepExpiredLeases(ctx, now, limit)
}

func TestCloseStepSweepsJoinsActiveSweepAndPreventsNewOnes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &blockingStepSweep{started: make(chan struct{}, 1), release: make(chan struct{})}
		service := Service{stores: ServiceStores{Steps: store, Dispatcher: recordStep(func(context.Context, StepEvent) error {
			return nil
		})}}
		service.sweepSteps(t.Context())
		<-store.started

		closed := make(chan struct{})
		go func() {
			service.CloseStepSweeps()
			close(closed)
		}()
		synctest.Wait()
		select {
		case <-closed:
			t.Error("shutdown returned before the sweep finished")
		default:
		}

		close(store.release)
		<-closed

		// Once the throttle expires, a sweep would start again without the shutdown gate.
		time.Sleep(lazyStepSweepInterval)
		service.sweepSteps(t.Context())
		synctest.Wait()
		if store.calls != 2 {
			t.Fatalf("sweep ran %d store calls, want 2", store.calls)
		}
	})
}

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

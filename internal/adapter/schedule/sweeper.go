package schedule

import (
	"context"
	"errors"
	"time"

	"github.com/OXeu/shinona/internal/pinagent"
)

const sweepBatchSize = 64

// Serve sweeps immediately and then periodically until ctx is canceled.
func (s *Service) Serve(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.lifetime(), cancel)
	defer stop()

	interval := s.SweepInterval
	if interval <= 0 {
		interval = 10 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for ctx.Err() == nil {
		if _, err := s.sweepOnce(ctx, ctx); err != nil && ctx.Err() == nil {
			s.logger().ErrorContext(ctx, "sweep schedules", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// SweepOnce disables expired schedules and claims one occurrence of each due schedule in the batch.
// Recurrences advance from the sweep time, coalescing any missed occurrences.
func (s *Service) SweepOnce(ctx context.Context) (int, error) {
	return s.sweepOnce(ctx, s.lifetime())
}

func (s *Service) sweepOnce(ctx, lifetime context.Context) (int, error) {
	if !s.admitRun() {
		return 0, context.Canceled
	}
	defer s.watchers.Done()
	now := s.now()
	_, expiryErr := s.Schedules.SweepExpiredSchedules(ctx, now, sweepBatchSize)
	items, err := s.Schedules.ListDueSchedules(ctx, now, sweepBatchSize)
	if err != nil {
		return 0, errors.Join(expiryErr, err)
	}
	count := 0
	err = expiryErr
	for _, item := range items {
		if ctx.Err() != nil {
			return count, errors.Join(err, ctx.Err())
		}
		claimed, claimedOK, claimErr := s.claim(ctx, item, now)
		err = errors.Join(err, claimErr)
		if !claimedOK {
			continue
		}
		count++
		agent, agentErr := s.enabledAgent(ctx, claimed.OwnerID, claimed.PinAgentID)
		_, dispatchErr := s.dispatch(ctx, lifetime, claimed, agent, triggerScheduled, agentErr)
		err = errors.Join(err, dispatchErr)
	}
	return count, err
}

func (s *Service) claim(ctx context.Context, due pinagent.Schedule, now time.Time) (pinagent.Schedule, bool, error) {
	release, err := s.mutations.Acquire(ctx, due.ID, false)
	if err != nil {
		return pinagent.Schedule{}, false, err
	}
	defer release()
	current, err := s.Schedules.GetSchedule(ctx, due.OwnerID, due.ID)
	if errors.Is(err, pinagent.ErrNotFound) {
		return pinagent.Schedule{}, false, nil
	}
	if err != nil {
		return pinagent.Schedule{}, false, err
	}
	if due.NextRunAt == nil || current.NextRunAt == nil || !current.NextRunAt.Equal(*due.NextRunAt) {
		return pinagent.Schedule{}, false, nil
	}
	next, err := nextAfterClaim(current, now)
	if err != nil {
		return pinagent.Schedule{}, false, err
	}
	return s.Schedules.ClaimScheduleRun(ctx, current.OwnerID, current.ID, *current.NextRunAt, next, now)
}

func nextAfterClaim(item pinagent.Schedule, now time.Time) (*time.Time, error) {
	if item.Kind == "once" || item.MaxRuns > 0 && item.RunCount >= item.MaxRuns-1 {
		return nil, nil
	}
	loc, err := loadTimezone(item.Timezone)
	if err != nil {
		return nil, err
	}
	next, err := cronOccurrence(item.CronExpr, now, loc)
	if err != nil || next == nil || !beforeExpiry(item, *next) {
		return nil, err
	}
	return next, nil
}

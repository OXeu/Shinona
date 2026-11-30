package run

import (
	"context"
	"errors"
	"log/slog"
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

func (w *Worker) turnInput(active *activeTurn, item Run, history []Exchange) Input {
	return Input{
		OwnerID: item.OwnerID, SessionID: item.SessionID, Prompt: item.Prompt,
		History: history, Payload: item.Payload, Steering: &active.steering,
		ReportParts: func(offset int, parts []TurnPart) {
			w.controls.reportParts(active, offset, parts)
		},
		FinalizeParts: func(count int) { w.controls.finalizeParts(active, count) },
		ReportContext: func(usage ContextUsage) {
			w.controls.reportContext(active, usage)
		},
	}
}

package webhook

import (
	"context"
	"time"
)

func (s *Service) SweepOnce(ctx context.Context) (int, error) {
	expired, err := s.Webhooks.SweepExpiredWebhooks(ctx, s.now(), 64)
	if err != nil {
		return 0, err
	}
	for _, hook := range expired {
		s.notifyDestroyed(ctx, hook, reasonExpired)
	}
	return len(expired), nil
}

func (s *Service) Serve(ctx context.Context) {
	interval := s.SweepInterval
	if interval <= 0 {
		interval = 15 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := s.SweepOnce(ctx); err != nil && ctx.Err() == nil {
				s.logger().ErrorContext(ctx, "sweep expired webhooks", "error", err)
			}
		}
	}
}

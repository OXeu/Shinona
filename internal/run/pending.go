package run

import (
	"context"
	"time"
)

type PendingDraft struct {
	Prompt string
	Images []Image
}

func (s *Service) TakeSteering(ctx context.Context, owner, sessionID, runID, messageID string) (PendingDraft, error) {
	return s.stores.Steering.TakeSteering(ctx, owner, sessionID, runID, messageID)
}

func (s *Service) TakeQueued(ctx context.Context, owner, sessionID, turnID string) (PendingDraft, error) {
	draft, err := s.stores.Turns.TakeQueued(ctx, owner, sessionID, turnID, time.Now().UTC())
	if err == nil {
		s.dispatchEligible(ctx, owner, sessionID)
	}
	return draft, err
}

func (s *Service) QueueSteering(ctx context.Context, owner, sessionID, runID, messageID string, options Options) error {
	if !validOptions(options) {
		return ErrOptions
	}
	item, err := s.prepareQueued(ctx, Run{OwnerID: owner, SessionID: sessionID, Payload: Payload{Options: options}})
	if err != nil {
		return err
	}
	err = s.stores.Steering.QueueSteering(ctx, item, runID, messageID)
	if err == nil {
		s.dispatchStep(ctx, item.ID)
	}
	return err
}

func (s *Service) SteerQueued(ctx context.Context, owner, sessionID, turnID, runID string) error {
	err := s.stores.Steering.SteerQueued(ctx, owner, sessionID, turnID, runID, time.Now().UTC())
	if err == nil {
		s.dispatchStep(ctx, runID)
	}
	return err
}

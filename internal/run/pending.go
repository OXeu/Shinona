package run

import (
	"context"
	"slices"
	"time"
)

type PendingDraft struct {
	Prompt string
	Images []Image
}

func (s *Service) TakeSteering(ctx context.Context, owner, sessionID, runID, messageID string) (PendingDraft, error) {
	if s.stores.Steering != nil {
		return s.stores.Steering.TakeSteering(ctx, owner, sessionID, runID, messageID)
	}
	var draft PendingDraft
	err := s.controls.updateSteering(owner, sessionID, runID, func(mailbox *Steering) error {
		return mailbox.take(messageID, func(message SteeringMessage) error {
			draft.Prompt = message.Text
			return nil
		})
	})
	return draft, err
}

func (s *Service) TakeQueued(ctx context.Context, owner, sessionID, turnID string) (PendingDraft, error) {
	draft, err := s.stores.Turns.TakeQueued(ctx, owner, sessionID, turnID, false, time.Now().UTC())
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
	err = s.queueSteering(ctx, item, runID, messageID)
	if err == nil {
		s.dispatchStep(ctx, item.ID)
	}
	return err
}

func (s *Service) queueSteering(ctx context.Context, item Run, runID, messageID string) error {
	if s.stores.Steering != nil {
		messages, err := s.stores.Steering.ListSteering(ctx, runID)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(messages, func(message SteeringMessage) bool { return message.ID == messageID && !message.Delivered }) {
			return ErrNotRunning
		}
		return s.stores.Steering.QueueSteering(ctx, item, messageID)
	}
	return s.controls.updateSteering(item.OwnerID, item.SessionID, runID, func(mailbox *Steering) error {
		return mailbox.take(messageID, func(message SteeringMessage) error {
			item.Prompt = message.Text
			_, err := s.stores.Turns.Enqueue(ctx, item, "", true)
			return err
		})
	})
}

func (s *Service) SteerQueued(ctx context.Context, owner, sessionID, turnID, runID string) error {
	if s.stores.Steering != nil {
		err := s.stores.Steering.SteerQueued(ctx, owner, sessionID, turnID, runID, time.Now().UTC())
		if err == nil {
			s.dispatchStep(ctx, runID)
		}
		return err
	}
	return s.controls.updateSteering(owner, sessionID, runID, func(mailbox *Steering) error {
		return mailbox.enqueue(func() (SteeringMessage, error) {
			draft, err := s.stores.Turns.TakeQueued(ctx, owner, sessionID, turnID, true, time.Now().UTC())
			return SteeringMessage{ID: turnID, Text: draft.Prompt}, err
		})
	})
}

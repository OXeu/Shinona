package pigo

import (
	"context"
	"slices"

	"github.com/sky-valley/pi/agent"
	"github.com/sky-valley/pi/ai"

	"github.com/OXeu/shinona/internal/run"
)

func (s *piStep) modelHistory(model ai.Model) (sessionHistory, error) {
	if s.compacted.checkpoint > 0 {
		return s.compacted, nil
	}
	history, err := conversationHistory(s.input.History, model)
	history.messages = append(history.messages, s.messages...)
	return history, err
}

func (s *piStep) trackCompaction(engine *agent.Agent, promptTime int64, loaded sessionHistory) {
	transform := engine.TransformContext
	var previousSummary string
	if loaded.checkpoint > 0 {
		previousSummary, _ = savedPiSummary(loaded.messages[0])
	}
	engine.TransformContext = func(ctx context.Context, messages []agent.AgentMessage) []agent.AgentMessage {
		projected := transform(ctx, messages)
		head, ok := ai.GetInitialSystemMessage(projected)
		if !ok || len(projected) < 2 {
			return projected
		}
		summary, summarized := savedPiSummary(projected[1])
		if summarized && (head.Timestamp != promptTime || len(projected) < len(messages) || summary != previousSummary) {
			active := slices.DeleteFunc(slices.Clone(projected), func(message agent.AgentMessage) bool {
				return message.MessageRole() == ai.RoleSystem
			})
			s.compacted = sessionHistory{messages: active, checkpoint: len(active)}
		}
		return projected
	}
}

func (s *piStep) drainSteering(ctx context.Context) (bool, error) {
	var messages []agent.AgentMessage
	var compacted sessionHistory
	var checkpoint run.StepCheckpoint
	build := func(texts []string) (run.StepCheckpoint, error) {
		messages = nil
		if len(texts) == 0 {
			return run.StepCheckpoint{}, nil
		}
		steering := steeringMessages(texts)
		messages = slices.Concat(s.messages, steering)
		compacted = s.compacted
		if compacted.checkpoint > 0 {
			compacted.messages = slices.Concat(compacted.messages, steering)
		}
		var err error
		checkpoint, err = s.checkpoint(messages, compacted)
		return checkpoint, err
	}
	if err := s.checkpointSteering(ctx, build); err != nil {
		return false, err
	}
	if messages == nil {
		return false, nil
	}
	s.messages, s.compacted, s.saved = messages, compacted, &checkpoint
	return true, nil
}

func (s *piStep) checkpointSteering(ctx context.Context, build func([]string) (run.StepCheckpoint, error)) error {
	if s.input.CheckpointSteering != nil {
		return s.input.CheckpointSteering(ctx, build)
	}
	var texts []string
	var err error
	if s.input.DrainSteering != nil {
		texts, err = s.input.DrainSteering(ctx)
	} else {
		texts = s.input.Steering.Drain()
	}
	if err != nil || len(texts) == 0 {
		return err
	}
	checkpoint, err := build(texts)
	if err != nil {
		return err
	}
	return s.persist(context.WithoutCancel(ctx), checkpoint)
}

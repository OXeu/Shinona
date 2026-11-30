package pigo

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/sky-valley/pi/agent"
	"github.com/sky-valley/pi/ai"
	"github.com/sky-valley/pi/coding"

	"github.com/OXeu/shinona/internal/run"
)

type piStep struct {
	input      run.Input
	messages   []agent.AgentMessage
	compacted  sessionHistory
	view       partProjection
	index      int
	window     int
	tokens     int
	toolTokens int
	usage      run.TokenUsage
	saved      *run.StepCheckpoint
	saveErr    error
	failure    *ai.AssistantMessage
	tools      *stepToolControl
	lastReport time.Time
}

func newPiStep(input run.Input, window int) (*piStep, error) {
	s := &piStep{
		input: input, messages: []agent.AgentMessage{userMessage(input)}, window: window, saved: input.Checkpoint,
		view: partProjection{toolCalls: make(map[string]int)},
	}
	checkpoint := input.Checkpoint
	if checkpoint == nil {
		return s, nil
	}
	s.index = checkpoint.StepIndex
	if len(checkpoint.AgentMessages) != 0 {
		messages, err := appendMessages(s.messages, checkpoint.AgentMessages)
		if err != nil {
			return nil, fmt.Errorf("decode step messages: %w", err)
		}
		s.messages = messages
	}
	if len(checkpoint.CompactedContext) != 0 {
		messages, boundary, err := decodeCompactedContext(checkpoint.CompactedContext)
		if err != nil {
			return nil, fmt.Errorf("decode step compaction: %w", err)
		}
		s.compacted = sessionHistory{messages: messages, checkpoint: boundary}
	}
	for _, message := range s.messages[1:] {
		s.view.addMessage(message, false)
		s.measure(message)
	}
	if checkpoint.ContextTokens > 0 {
		s.tokens = checkpoint.ContextTokens
	}
	if checkpoint.TokenUsage != nil {
		s.usage = *checkpoint.TokenUsage
	}
	if checkpoint.Parts != nil {
		// Replay gives the tool IDs and offsets. The saved parts retain rendered
		// UI, which is omitted from the tool results stored for the model.
		s.view.parts = slices.Clone(checkpoint.Parts)
	}
	return s, nil
}

func (s *piStep) isYield() bool {
	return s.input.IsYieldCancel != nil && s.input.IsYieldCancel()
}

func (s *piStep) lastAssistant() *ai.AssistantMessage {
	return assistantMessage(s.messages[len(s.messages)-1])
}

func (s *piStep) measure(message agent.AgentMessage) {
	if entry := assistantMessage(message); entry != nil {
		if tokens := contextTokens(entry.Usage); tokens > 0 {
			s.tokens = tokens
		}
		s.toolTokens = 0
		s.usage.Input = addTokenCount(s.usage.Input, entry.Usage.Input)
		s.usage.Input = addTokenCount(s.usage.Input, entry.Usage.CacheWrite)
		s.usage.Cached = addTokenCount(s.usage.Cached, entry.Usage.CacheRead)
		s.usage.Output = addTokenCount(s.usage.Output, entry.Usage.Output)
	} else if message.MessageRole() == ai.RoleToolResult {
		s.toolTokens += coding.EstimateMessageTokens(message)
	}
}

func (s *piStep) record(ctx context.Context, message agent.AgentMessage) error {
	s.messages = append(s.messages, message)
	if s.compacted.checkpoint > 0 {
		s.compacted.messages = append(s.compacted.messages, message)
	}
	s.view.addMessage(message, false)
	s.measure(message)
	checkpoint, err := s.checkpoint(s.messages, s.compacted)
	if err == nil {
		err = s.persist(ctx, checkpoint)
	}
	if err != nil {
		s.saveErr = err
		s.tools.cancel()
		return err
	}
	s.progress(s.view.parts)
	return nil
}

func (s *piStep) checkpoint(messages []agent.AgentMessage, compacted sessionHistory) (run.StepCheckpoint, error) {
	checkpoint := run.StepCheckpoint{StepIndex: s.index, Parts: slices.Clone(s.view.parts), ContextTokens: s.tokens, ContextWindow: s.window}
	if s.usage != (run.TokenUsage{}) {
		usage := s.usage
		checkpoint.TokenUsage = &usage
	}
	var err error
	checkpoint.AgentMessages, err = encodeTurnMessages(messages)
	if err == nil && compacted.checkpoint > 0 {
		checkpoint.CompactedContext, err = encodeCompactedContext(
			compacted.messages[:compacted.checkpoint], compacted.messages[compacted.checkpoint:])
	}
	return checkpoint, err
}

func (s *piStep) persist(ctx context.Context, checkpoint run.StepCheckpoint) error {
	if s.input.SaveCheckpoint != nil {
		if err := s.input.SaveCheckpoint(ctx, checkpoint); err != nil {
			return fmt.Errorf("save Pi step checkpoint: %w", err)
		}
	}
	s.saved = &checkpoint
	return nil
}

func (s *piStep) result(ctx context.Context, outcome run.StepOutcome, err error) (run.StepResult, error) {
	if s.saveErr != nil && outcome != run.StepStopped {
		outcome = run.StepYielded
	}
	step := run.StepResult{Outcome: outcome, StepIndex: s.index, Checkpoint: s.saved}
	if s.saved != nil {
		step.Result = s.saved.Result()
	}
	if outcome == run.StepYielded || outcome == run.StepContinue && err == nil {
		if s.saved != nil {
			step.StepIndex++
			checkpoint := *s.saved
			checkpoint.StepIndex = step.StepIndex
			step.Checkpoint = &checkpoint
		}
		return step, err
	}
	return s.terminalResult(ctx, step, err)
}

func (s *piStep) terminalResult(ctx context.Context, step run.StepResult, err error) (run.StepResult, error) {
	if step.Outcome == run.StepStopped {
		return step, ctx.Err()
	}
	if s.failure != nil {
		view := partProjection{parts: slices.Clone(step.Result.Parts)}
		view.addMessage(s.failure, false)
		step.Result.Parts = view.parts
	}
	if step.Outcome == run.StepDone {
		message := s.lastAssistant()
		step.Result.Parts = s.finalParts(message)
		step.Result, err = finalAnswer(step.Result, message, err)
	}
	if err != nil {
		step.Outcome = run.StepFailed
	}
	return step, err
}

func (s *piStep) finalParts(message *ai.AssistantMessage) []run.TurnPart {
	suffix := partProjection{toolCalls: make(map[string]int)}
	suffix.addMessage(message, true)
	full := partProjection{toolCalls: make(map[string]int)}
	full.addMessage(message, false)
	start := max(0, len(s.view.parts)-len(full.parts))
	return slices.Concat(s.view.parts[:start], suffix.parts)
}

func (s *piStep) progress(parts []run.TurnPart) {
	if s.input.OnProgress != nil {
		s.input.OnProgress(parts, run.ContextUsage{
			Tokens: clampTokenCount(s.tokens + s.toolTokens), Window: clampTokenCount(s.window), Estimated: s.toolTokens > 0,
		})
	} else if s.input.ReportParts != nil {
		s.input.ReportParts(0, parts)
	}
}

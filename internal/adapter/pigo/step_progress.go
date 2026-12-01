package pigo

import (
	"context"
	"slices"
	"time"

	"github.com/sky-valley/pi/agent"
	"github.com/sky-valley/pi/ai"

	"github.com/OXeu/shinona/internal/run"
)

func (s *piStep) event(ctx context.Context, event agent.AgentEvent) error {
	if ctx.Err() != nil || s.tools.detached.Load() {
		return nil
	}
	switch event.Type {
	case agent.EvMessageEnd:
		if message := assistantMessage(event.Message); message != nil && !successfulResponse(message) {
			s.failure = message
			return nil
		}
		if role := event.Message.MessageRole(); role == ai.RoleAssistant || role == ai.RoleToolResult {
			return s.record(ctx, event.Message)
		}
	case agent.EvMessageUpdate:
		if message := assistantMessage(event.Message); message != nil {
			s.liveAssistant(message)
		}
	case agent.EvToolExecutionStart, agent.EvToolExecutionUpdate:
		update, _ := event.PartialResult.(agent.AgentToolResult)
		s.liveTool(event.ToolCallID, update)
	}
	return nil
}

func (s *piStep) liveAssistant(message *ai.AssistantMessage) {
	if time.Since(s.lastReport) < 150*time.Millisecond {
		return
	}
	parts := slices.Clone(s.view.parts)
	for _, block := range message.Content {
		if part, ok := textPart(block, true); ok {
			parts = append(parts, part)
		}
	}
	s.progress(parts)
	s.lastReport = time.Now()
}

func (s *piStep) liveTool(id string, update agent.AgentToolResult) {
	index, ok := s.view.toolCalls[id]
	if !ok || index >= len(s.view.parts) || (len(update.Content) != 0 && time.Since(s.lastReport) < 150*time.Millisecond) {
		return
	}
	parts := slices.Clone(s.view.parts)
	parts[index].Status = string(run.Running)
	parts[index].Output = toolOutput(update.Content)
	s.progress(parts)
	s.lastReport = time.Now()
}

func (s *piStep) progress(parts []run.TurnPart) {
	s.progressMu.Lock()
	defer s.progressMu.Unlock()
	s.publishProgress(parts, run.ContextUsage{
		Tokens: clampTokenCount(s.tokens + s.toolTokens), Window: clampTokenCount(s.window), Estimated: s.toolTokens > 0,
	})
}

// Usage arrives from the provider's streaming goroutine.
func (s *piStep) reportUsage(usage run.ContextUsage) {
	s.progressMu.Lock()
	defer s.progressMu.Unlock()
	s.publishProgress(s.reportedParts, usage)
}

func (s *piStep) publishProgress(parts []run.TurnPart, usage run.ContextUsage) {
	if s.input.OnProgress == nil || (usage == s.reportedUsage && slices.Equal(parts, s.reportedParts)) {
		return
	}
	s.reportedParts, s.reportedUsage = slices.Clone(parts), usage
	s.input.OnProgress(parts, usage)
}

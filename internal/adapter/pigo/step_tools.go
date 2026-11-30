package pigo

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/sky-valley/pi/agent"
	"github.com/sky-valley/pi/ai"

	"github.com/OXeu/shinona/internal/sandbox"
)

type stepToolControl struct {
	runID    string
	isYield  func() bool
	cancel   context.CancelFunc
	detached atomic.Bool
}

func runBash(ctx context.Context, ws sandbox.Workspace, step *stepToolControl, id string,
	command sandbox.Command, update agent.ToolUpdateFunc,
) (sandbox.Result, error) {
	if step == nil {
		return ws.Exec(ctx, command)
	}
	// Tool IDs are provider-generated and may repeat across turns in a project.
	key := id
	if step.runID != "" {
		key = step.runID + ":" + id
	}
	options := sandbox.DurableExecOptions{
		KillOnCancel: func(context.Context) bool { return !step.isYield() },
		OnUpdate: func(stdout, stderr string) {
			if update != nil {
				update(textResult(failedCommandOutput(sandbox.Result{Stdout: stdout, Stderr: stderr})))
			}
		},
	}
	var result sandbox.Result
	var err error
	if durable, ok := ws.(sandbox.DurableExecWorkspace); ok {
		result, err = durable.ExecDurable(ctx, key, command, options)
	} else {
		result, err = sandbox.RunDurableCommand(ctx, ws, key, command, options)
	}
	if errors.Is(err, sandbox.ErrDurableDetached) {
		step.detached.Store(true)
		step.cancel()
	}
	return result, err
}

func pendingToolCalls(messages []agent.AgentMessage) (*ai.AssistantMessage, []ai.ToolCall) {
	finished := make(map[string]bool)
	for i := len(messages) - 1; i >= 0; i-- {
		switch entry := messages[i].(type) {
		case ai.ToolResultMessage:
			finished[entry.ToolCallID] = true
		default:
			if assistant := assistantMessage(entry); assistant != nil {
				var pending []ai.ToolCall
				for _, block := range assistant.Content {
					if call, ok := block.(ai.ToolCall); ok && !finished[call.ID] {
						pending = append(pending, call)
					}
				}
				return assistant, pending
			}
		}
	}
	return nil, nil
}

func (s *piStep) resumeTools(ctx context.Context, loadout toolLoadout,
	assistant *ai.AssistantMessage, pending []ai.ToolCall,
) error {
	for _, call := range pending {
		options := agent.RunToolCallOptions{Tools: loadout.tools, AssistantMessage: assistant}
		options.OnUpdate = func(update agent.AgentToolResult) {
			s.liveTool(call.ID, update)
		}
		outcome := agent.AgentToolCallOutcome{ToolCall: call}
		s.liveTool(call.ID, agent.AgentToolResult{})
		if assistant.StopReason == ai.StopLength {
			outcome.Result = textResult(fmt.Sprintf("Tool call %q was not executed because its arguments may be truncated.", call.Name))
			outcome.IsError = true
		} else {
			outcome = agent.RunToolCall(ctx, call, options)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		message := ai.ToolResultMessage{
			ToolCallID: call.ID, ToolName: call.Name, Content: outcome.Result.Content, Details: outcome.Result.Details,
			Usage: outcome.Result.Usage, IsError: outcome.IsError, DurationMs: outcome.DurationMs, Timestamp: time.Now().UnixMilli(),
		}
		if err := s.record(ctx, message); err != nil {
			return err
		}
	}
	return nil
}

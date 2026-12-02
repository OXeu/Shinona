package schedule

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"strings"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

const scheduleSchema = `{
  "type": "object",
  "required": ["action"],
  "additionalProperties": false,
  "properties": {
    "action": {"type": "string", "enum": ["list", "get", "create", "update", "pause", "resume", "delete", "runs"]},
    "id": {"type": "string", "description": "Schedule ID. Required for get, update, pause, resume, delete, and runs."},
    "name": {"type": "string", "minLength": 1, "maxLength": 80},
    "prompt": {"type": "string", "minLength": 1, "maxLength": 4000},
    "kind": {"type": "string", "enum": ["cron", "once"]},
    "cron": {"type": "string", "description": "Five-field cron expression or a supported cron macro."},
    "timezone": {"type": "string", "default": "UTC", "description": "IANA timezone for the cron expression."},
    "run_at": {"type": "string", "format": "date-time", "description": "Absolute time for a one-shot schedule."},
    "delay_seconds": {"type": "integer", "minimum": 1, "description": "Relative delay for a one-shot schedule."},
    "session_mode": {"type": "string", "enum": ["main", "isolated"], "default": "main"},
    "overlap_policy": {"type": "string", "enum": ["skip", "queue"], "default": "skip"},
    "enabled": {"type": "boolean", "default": true},
    "timeout_seconds": {"type": "integer", "minimum": 0, "description": "Seconds until expiration. Use 0 to clear expiration."},
    "expires_at": {"type": "string", "format": "date-time", "description": "Absolute expiration instead of timeout_seconds."},
    "max_runs": {"type": "integer", "minimum": 0, "description": "Automatic occurrence limit. Use 0 for no limit."},
    "notify_mode": {"type": "string", "enum": ["agent", "silent", "always", "on_error"], "default": "agent"},
    "notify_channels": {"type": "array", "items": {"type": "string"}, "description": "Notification channel names."},
    "limit": {"type": "integer", "minimum": 1, "maximum": 100, "default": 20}
  }
}`

type toolInput struct {
	UpdateInput
	Action string `json:"action"`
	ID     string `json:"id"`
	Limit  int    `json:"limit"`
}

func (s *Service) Tools(owner, pinAgentID string) []run.Tool {
	return []run.Tool{{
		Name: "schedule", Label: "Schedule",
		Description: "Manage this Pin Agent's recurring jobs and one-shot timers.",
		Schema:      []byte(scheduleSchema),
		Execute: func(ctx context.Context, args map[string]any) (run.ToolResult, error) {
			if _, err := s.enabledAgent(ctx, owner, pinAgentID); err != nil {
				return run.ToolResult{}, err
			}
			input, err := decodeToolInput(args)
			if err != nil {
				return run.ToolResult{}, err
			}
			value, err := s.executeTool(ctx, owner, pinAgentID, input)
			if err != nil {
				return run.ToolResult{}, err
			}
			result, err := json.Marshal(value)
			return run.ToolResult{Text: string(result)}, err
		},
	}}
}

func decodeToolInput(args map[string]any) (toolInput, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return toolInput{}, fmt.Errorf("%w: invalid schedule arguments: %w", pinagent.ErrInvalid, err)
	}
	var input toolInput
	if err := json.Unmarshal(raw, &input, json.RejectUnknownMembers(true)); err != nil {
		return toolInput{}, fmt.Errorf("%w: invalid schedule arguments: %w", pinagent.ErrInvalid, err)
	}
	input.ID = strings.TrimSpace(input.ID)
	return input, nil
}

func (s *Service) executeTool(ctx context.Context, owner, pinAgentID string, input toolInput) (any, error) {
	switch input.Action {
	case "list":
		return s.List(ctx, owner, pinAgentID)
	case "create":
		return s.create(ctx, owner, pinAgentID, input.UpdateInput)
	case "get", "update", "pause", "resume", "delete", "runs":
		if input.ID == "" {
			return nil, invalid("id is required for " + input.Action)
		}
	default:
		return nil, invalid("invalid schedule action")
	}
	switch input.Action {
	case "get":
		return s.Get(ctx, owner, pinAgentID, input.ID)
	case "update":
		return s.Update(ctx, owner, pinAgentID, input.ID, input.UpdateInput)
	case "pause", "resume":
		return s.SetEnabled(ctx, owner, pinAgentID, input.ID, input.Action == "resume")
	case "runs":
		return s.ListRuns(ctx, owner, pinAgentID, input.ID, input.Limit)
	default: // delete
		err := s.Delete(ctx, owner, pinAgentID, input.ID)
		return map[string]any{"id": input.ID, "deleted": true}, err
	}
}

func PromptSection() string {
	return `### Schedules

Use the schedule tool for recurring work and delayed tasks. Create a cron schedule with a name, a task prompt,
kind="cron", a five-field cron expression in cron, and an IANA timezone when local time matters. Create a one-shot
timer with kind="once" and either an RFC 3339 run_at or a delay_seconds. Schedules use UTC by default.

Use list and get to inspect schedules, update to change them, pause and resume to control automatic runs,
delete to remove a schedule, and runs to inspect its history. Use session_mode="isolated" for work that needs
a fresh conversation in the same project. In the main session, overlap_policy="queue" waits behind active work,
and overlap_policy="skip" skips that automatic occurrence.

A <system-message type="schedule"> turn delivers the saved task prompt and identifies the schedule and run.
Carry out that task and summarize its result or any error. If the notify tool is available, use it when the task
calls for a notification or when you need to silence that run.`
}

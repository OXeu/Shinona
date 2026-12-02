package notify

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"strings"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

const notifySchema = `{
  "type": "object",
  "required": ["action"],
  "additionalProperties": false,
  "properties": {
    "action": {"type": "string", "enum": ["list_channels", "send", "silence"]},
    "title": {"type": "string", "minLength": 1, "description": "Required for send."},
    "body": {"type": "string", "minLength": 1, "description": "Required for send."},
    "severity": {"type": "string", "enum": ["info", "warn", "urgent"], "default": "info"},
    "channels": {
      "type": "array", "items": {"type": "string", "minLength": 1},
      "description": "Enabled channel names. Omit to use all enabled channels."
    },
    "reason": {"type": "string", "minLength": 1, "description": "Why this turn is quiet. Required for silence."}
  }
}`

type toolInput struct {
	Action   string   `json:"action"`
	Title    string   `json:"title"`
	Body     string   `json:"body"`
	Severity string   `json:"severity"`
	Channels []string `json:"channels"`
	Reason   string   `json:"reason"`
}

type toolChannel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

func (s *Service) Tools(owner, pinAgentID, sessionID string) []run.Tool {
	return s.tools(owner, DispatchInput{PinAgentID: pinAgentID, SessionID: sessionID, Source: "agent"})
}

// ToolsForScheduledTurn attaches the exact schedule run to notifications from this turn.
func (s *Service) ToolsForScheduledTurn(owner, pinAgentID, sessionID string, system run.SystemMessage) []run.Tool {
	return s.tools(owner, DispatchInput{
		PinAgentID: pinAgentID, SessionID: sessionID, Source: "agent",
		ScheduleID: system.ScheduleID, ScheduleRunID: system.ScheduleRunID,
	})
}

func (s *Service) tools(owner string, scope DispatchInput) []run.Tool {
	return []run.Tool{{
		Name: "notify", Label: "Notify",
		Description: "List notification channels, send an account notification, or silence this automated check.",
		Schema:      []byte(notifySchema),
		Execute: func(ctx context.Context, args map[string]any) (run.ToolResult, error) {
			agent, err := s.Agents.GetPinAgent(ctx, owner, scope.PinAgentID)
			if err != nil {
				return run.ToolResult{}, err
			}
			if !agent.HasPlugin(run.PluginNotify) {
				return run.ToolResult{}, pinagent.ErrDisabled
			}
			raw, err := json.Marshal(args)
			if err != nil {
				return run.ToolResult{}, fmt.Errorf("%w: invalid notify arguments", pinagent.ErrInvalid)
			}
			var input toolInput
			if err := json.Unmarshal(raw, &input, json.RejectUnknownMembers(true)); err != nil {
				return run.ToolResult{}, fmt.Errorf("%w: invalid notify arguments", pinagent.ErrInvalid)
			}
			notice := scope
			notice.SessionID = cmp.Or(notice.SessionID, agent.SessionID)
			value, err := s.executeTool(ctx, owner, notice, input)
			if err != nil {
				return run.ToolResult{}, err
			}
			encoded, err := json.Marshal(value)
			return run.ToolResult{Text: string(encoded)}, err
		},
	}}
}

func (s *Service) executeTool(ctx context.Context, owner string, notice DispatchInput, input toolInput) (any, error) {
	switch input.Action {
	case "list_channels":
		return s.toolChannels(ctx, owner)
	case "send":
		if strings.TrimSpace(input.Body) == "" {
			return nil, fmt.Errorf("%w: body is required for send", pinagent.ErrInvalid)
		}
		notice.Title, notice.Body, notice.Severity = input.Title, input.Body, input.Severity
		notice.External, notice.ChannelNames = true, input.Channels
		return s.Dispatch(ctx, owner, notice)
	case "silence":
		reason := strings.TrimSpace(input.Reason)
		if reason == "" {
			return nil, fmt.Errorf("%w: reason is required for silence", pinagent.ErrInvalid)
		}
		notice.Title, notice.Body, notice.Silenced = "Automated check silenced", reason, true
		saved, err := s.Dispatch(ctx, owner, notice)
		if err == nil && s.OnSilence != nil {
			err = s.OnSilence(ctx, saved)
		}
		return saved, err
	default:
		return nil, fmt.Errorf("%w: unknown notify action", pinagent.ErrInvalid)
	}
}

func (s *Service) toolChannels(ctx context.Context, owner string) ([]toolChannel, error) {
	channels, err := s.ListChannels(ctx, owner)
	if err != nil {
		return nil, err
	}
	enabled := make([]toolChannel, 0, len(channels))
	for _, ch := range channels {
		if ch.Enabled {
			enabled = append(enabled, toolChannel{ID: ch.ID, Name: ch.Name, Kind: ch.Kind})
		}
	}
	return enabled, nil
}

func PromptSection() string {
	return `### Notifications

Use notify with action "list_channels" to find enabled channels. Use "send" with a clear title and body when the user
should know about a meaningful outcome. Use "warn" for issues needing attention and "urgent" for issues requiring immediate
action. Specify channel names to target a subset. Without channel names, delivery uses the account's enabled channels
subject to notification preferences.

When a scheduled inspection finds nothing anomalous, call notify with action "silence" and a brief reason instead of sending
a routine success message. Silence records the reason in the notification center without pushing it to external channels.

External notifications also reach the account's browser subscriptions when Web Push is enabled.`
}

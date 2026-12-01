package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

const webhookSchema = `{
  "type": "object",
  "required": ["action"],
  "additionalProperties": false,
  "properties": {
    "action": {"type": "string", "enum": ["list", "get", "create", "update", "delete", "rotate"]},
    "id": {"type": "string", "description": "Webhook ID for get, update, delete, or rotate."},
    "name": {"type": "string", "description": "Webhook name, required for create."},
    "timeout_seconds": {
      "type": "integer", "minimum": 0, "default": 3600,
      "description": "Seconds until expiration. Use 0 for no expiration. Updating this field restarts the timeout."
    },
    "max_calls": {
      "type": "integer", "minimum": 0, "default": 1,
      "description": "Maximum total calls. Use 0 for unlimited calls. The default destroys the webhook after one call."
    },
    "secret_mode": {"type": "string", "enum": ["none", "bearer", "hmac"], "description": "Authentication mode for create."}
  }
}`

func (s *Service) Tools(owner, pinAgentID string) []run.Tool {
	return []run.Tool{{
		Name: "webhook", Label: "Webhook",
		Description: "Manage this Pin Agent's webhooks. Create and rotate return the URL and any secret once.",
		Schema:      json.RawMessage(webhookSchema),
		Execute: func(ctx context.Context, args map[string]any) (run.ToolResult, error) {
			raw, err := json.Marshal(args)
			if err != nil {
				return run.ToolResult{}, fmt.Errorf("%w: invalid webhook arguments: %w", pinagent.ErrInvalid, err)
			}
			var input toolInput
			if err := json.Unmarshal(raw, &input); err != nil {
				return run.ToolResult{}, fmt.Errorf("%w: invalid webhook arguments: %w", pinagent.ErrInvalid, err)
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

type toolInput struct {
	Action         string  `json:"action"`
	ID             string  `json:"id"`
	SecretMode     string  `json:"secret_mode"`
	Name           *string `json:"name"`
	TimeoutSeconds *int64  `json:"timeout_seconds"`
	MaxCalls       *int64  `json:"max_calls"`
}

func (s *Service) executeTool(ctx context.Context, owner, pinAgentID string, input toolInput) (any, error) {
	agent, err := s.Agents.GetPinAgent(ctx, owner, pinAgentID)
	if err != nil {
		return nil, err
	}
	if !agent.HasPlugin(run.PluginWebhook) {
		return nil, pinagent.ErrDisabled
	}
	id := strings.TrimSpace(input.ID)
	switch input.Action {
	case "list":
		return s.List(ctx, owner, pinAgentID)
	case "create":
		if input.Name == nil {
			return nil, fmt.Errorf("%w: name is required for create", pinagent.ErrInvalid)
		}
		issued, err := s.create(ctx, owner, pinAgentID, CreateInput{
			Name: *input.Name, TimeoutSeconds: input.TimeoutSeconds, MaxCalls: input.MaxCalls, SecretMode: input.SecretMode,
		})
		return issued.toolValue(), err
	case "get", "update", "delete", "rotate":
		if id == "" {
			return nil, fmt.Errorf("%w: id is required for %s", pinagent.ErrInvalid, input.Action)
		}
	default:
		return nil, fmt.Errorf("%w: invalid webhook action", pinagent.ErrInvalid)
	}

	switch input.Action {
	case "get":
		return s.Get(ctx, owner, pinAgentID, id)
	case "update":
		return s.Update(ctx, owner, pinAgentID, id, UpdateInput{
			Name: input.Name, TimeoutSeconds: input.TimeoutSeconds, MaxCalls: input.MaxCalls,
		})
	case "delete":
		err := s.Delete(ctx, owner, pinAgentID, id, false)
		return map[string]any{"id": id, "deleted": true}, err
	default: // rotate
		issued, err := s.Rotate(ctx, owner, pinAgentID, id)
		return issued.toolValue(), err
	}
}

type toolIssuedWebhook struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	URL            string     `json:"url"`
	SecretMode     string     `json:"secretMode"`
	Secret         string     `json:"secret,omitempty"`
	TimeoutSeconds int64      `json:"timeoutSeconds"`
	ExpiresAt      *time.Time `json:"expiresAt"`
	MaxCalls       int64      `json:"maxCalls"`
	CallCount      int64      `json:"callCount"`
}

func (issued IssuedWebhook) toolValue() toolIssuedWebhook {
	hook := issued.Webhook
	return toolIssuedWebhook{
		ID: hook.ID, Name: hook.Name, URL: issued.URL, SecretMode: hook.SecretMode, Secret: issued.Secret,
		TimeoutSeconds: hook.TimeoutSeconds, ExpiresAt: hook.ExpiresAt, MaxCalls: hook.MaxCalls, CallCount: hook.CallCount,
	}
}

func PromptSection() string {
	return `### Webhook triggers

Use the webhook tool with action set to list, get, create, update, delete, or rotate. Save the URL and any secret
returned by create or rotate. timeout_seconds defaults to 3600, and 0 means the webhook never expires.
max_calls defaults to 1, which destroys the webhook after one call. Use 0 for unlimited calls.

For recurring or cron tasks, create a webhook with webhook(action="create", name=..., max_calls=0, timeout_seconds=0)
or set the limits you need. Configure crontab inside the sandbox to POST to the returned URL on schedule and ensure
the cron service is running in the sandbox.

    curl -fsS -X POST "<url>" -H "Content-Type: application/json" -d '{"task":"..."}'

For a delayed reminder or callback, create a one-shot webhook with max_calls=1 and a timeout that covers the delay.
Run a detached sleep or an asynchronous timeout command in the sandbox.

    nohup sh -c 'sleep <seconds> && curl -fsS -X POST "<url>" -d "..."' >/dev/null 2>&1 &

When a webhook expires, reaches its call limit, or is removed by a user, you will receive a
<system-message type="webhook-destroyed"> notification. Remove the corresponding sandbox crontab entry when the
webhook is destroyed. If you delete it with the webhook tool, clean up the entry after the tool confirms deletion.`
}

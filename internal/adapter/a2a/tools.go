package a2a

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

func (s *Service) Tools(owner, pinAgentID string) []run.Tool {
	return []run.Tool{
		{
			Name: "a2a_peers", Label: "Discover A2A targets",
			Description: "List Pin Agents enabled as targets for this agent and enabled external A2A peers in this account.",
			Schema:      json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
			Execute: func(ctx context.Context, _ map[string]any) (run.ToolResult, error) {
				caller, err := s.Agents.GetPinAgent(ctx, owner, pinAgentID)
				if err != nil {
					return run.ToolResult{}, err
				}
				if !caller.HasPlugin(run.PluginA2A) {
					return run.ToolResult{}, pinagent.ErrDisabled
				}
				return toolResult(s.DiscoverTargets(ctx, owner, pinAgentID))
			},
		},
		{
			Name: "a2a_send", Label: "Send A2A message",
			Description: "Send a message to another agent. Set wait to false to receive the result in a later system turn.",
			Schema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"target_kind": {"type": "string", "enum": ["agent", "peer", "card_url"]},
					"target_id": {"type": "string", "description": "ID of a discovered agent or peer"},
					"card_url": {"type": "string", "description": "Agent Card URL for a card_url target"},
					"text": {"type": "string", "minLength": 1},
					"wait": {"type": "boolean", "default": true}
				},
				"required": ["target_kind", "text"],
				"additionalProperties": false
			}`),
			Execute: func(ctx context.Context, args map[string]any) (run.ToolResult, error) {
				kind, _ := args["target_kind"].(string)
				id, _ := args["target_id"].(string)
				card, _ := args["card_url"].(string)
				text, _ := args["text"].(string)
				wait := true
				if value, provided := args["wait"]; provided {
					var ok bool
					if wait, ok = value.(bool); !ok {
						return run.ToolResult{}, fmt.Errorf("%w: wait must be a boolean", pinagent.ErrInvalid)
					}
				}
				return toolResult(s.Send(ctx, owner, pinAgentID, SendRequest{
					TargetKind: kind, TargetID: id, CardURL: card, Text: text, Wait: wait,
				}))
			},
		},
	}
}

func toolResult(value any, err error) (run.ToolResult, error) {
	if err != nil {
		return run.ToolResult{}, err
	}
	data, err := json.Marshal(value)
	return run.ToolResult{Text: string(data)}, err
}

func PromptSection() string {
	return "Use a2a_peers to discover enabled Pin Agent targets and enabled external peers. " +
		"Use a2a_send with target_kind agent or peer and the target_id, " +
		"or use target_kind card_url with an external Agent Card URL. " +
		"By default a2a_send waits for the reply. Set wait to false to receive a pending result in a later A2A system turn."
}

package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/google/uuid"

	"github.com/OXeu/shinona/internal/adapter/a2a"
	"github.com/OXeu/shinona/internal/adapter/pigo"
	"github.com/OXeu/shinona/internal/adapter/rest"
	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/adapter/webhook"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

type PinAgentPluginToolSource struct {
	pinAgents pinagent.AgentStore
	a2a       *a2a.Service
	webhooks  *webhook.Service
}

var _ pigo.PluginToolSource = PinAgentPluginToolSource{}

func (s PinAgentPluginToolSource) OpenPluginTools(ctx context.Context, input run.Input) ([]run.Tool, string, func() error, error) {
	options := input.Payload.Options
	if !options.A2A && !options.Webhook {
		return nil, "", nil, nil
	}
	agent, err := s.pinAgents.GetPinAgentBySession(ctx, input.OwnerID, input.SessionID)
	if errors.Is(err, pinagent.ErrNotFound) {
		return nil, "", nil, nil
	}
	if err != nil {
		return nil, "", nil, err
	}
	var tools []run.Tool
	var sections []string
	if options.A2A {
		tools = append(tools, s.a2a.Tools(agent.OwnerID, agent.ID)...)
		sections = append(sections, a2a.PromptSection())
	}
	if options.Webhook {
		tools = append(tools, s.webhooks.Tools(agent.OwnerID, agent.ID)...)
		sections = append(sections, webhook.PromptSection())
	}
	return tools, strings.Join(sections, "\n\n"), nil, nil
}

func (r *runtime) pinAgentServices(ctx context.Context, store *sqlstore.PinAgentStore,
	runs *run.Service, logger *slog.Logger,
) *rest.PinAgentServices {
	agents := &a2a.Service{
		Agents: store, Peers: store, Tasks: store, Targets: store, Runner: runs,
		Origin: r.origin.String, Lifetime: ctx, Logger: logger,
	}
	hooks := &webhook.Service{
		Agents: store, Webhooks: store, Submitter: runs, Origin: r.webhookOrigin.String, Logger: logger,
	}
	r.plugins = PinAgentPluginToolSource{pinAgents: store, a2a: agents, webhooks: hooks}
	return &rest.PinAgentServices{
		Agents: pinagent.Service{Store: store, NewID: uuid.NewString}, A2A: agents, Webhooks: hooks,
	}
}

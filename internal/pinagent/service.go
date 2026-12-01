package pinagent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/OXeu/shinona/internal/mcpconfig"
	"github.com/OXeu/shinona/internal/run"
)

// Service owns Pin Agent settings and creation of their backing conversations.
type Service struct {
	Store AgentStore
	NewID func() string
}

func (s Service) List(ctx context.Context, owner string) ([]Agent, error) {
	return s.Store.ListPinAgents(ctx, owner)
}

func (s Service) Get(ctx context.Context, owner, id string) (Agent, error) {
	return s.Store.GetPinAgent(ctx, owner, id)
}

func (s Service) Create(ctx context.Context, owner string, draft AgentDraft) (Agent, string, error) {
	if err := validateDraft(&draft); err != nil {
		return Agent{}, "", err
	}
	if draft.Name == nil {
		return Agent{}, "", fmt.Errorf("%w: name is required", ErrInvalid)
	}
	raw, hash := GenerateToken("a2a_")
	agent := Agent{
		ID: s.NewID(), OwnerID: owner, SessionID: s.NewID(),
		Name: *draft.Name, Description: stringValue(draft.Description), ProjectID: stringValue(draft.ProjectID),
		SystemPrompt: stringValue(draft.SystemPrompt), Model: stringValue(draft.Model), Thinking: stringValue(draft.Thinking),
		EnabledTools: run.BuiltinTools, A2ATokenHash: hash,
	}
	if draft.EnabledTools != nil {
		agent.EnabledTools = *draft.EnabledTools
	}
	if draft.EnabledPlugins != nil {
		agent.EnabledPlugins = *draft.EnabledPlugins
	}
	if draft.MCPServers != nil {
		agent.MCPServers = *draft.MCPServers
	}
	created, err := s.Store.CreatePinAgent(ctx, agent)
	if err != nil {
		return Agent{}, "", err
	}
	return created, raw, nil
}

func (s Service) Update(ctx context.Context, owner, id string, draft AgentDraft) (Agent, error) {
	if err := validateDraft(&draft); err != nil {
		return Agent{}, err
	}
	return s.Store.UpdatePinAgent(ctx, owner, id, draft)
}

func (s Service) Delete(ctx context.Context, owner, id string) error {
	return s.Store.DeletePinAgent(ctx, owner, id)
}

func (s Service) RotateA2AToken(ctx context.Context, owner, id string) (Agent, string, error) {
	raw, hash := GenerateToken("a2a_")
	agent, err := s.Store.RotatePinAgentA2AToken(ctx, owner, id, hash)
	if err != nil {
		return Agent{}, "", err
	}
	return agent, raw, nil
}

func validateDraft(draft *AgentDraft) error {
	if draft.Name != nil && (strings.TrimSpace(*draft.Name) == "" || utf8.RuneCountInString(*draft.Name) > run.MaxTitleRunes) {
		return fmt.Errorf("%w: name must have 1 to %d characters", ErrInvalid, run.MaxTitleRunes)
	}
	if draft.SystemPrompt != nil && utf8.RuneCountInString(*draft.SystemPrompt) > 16_000 {
		return fmt.Errorf("%w: systemPrompt must have at most 16000 characters", ErrInvalid)
	}
	if draft.Model != nil {
		model := strings.TrimSpace(*draft.Model)
		if len(model) > run.MaxModelBytes {
			return fmt.Errorf("%w: model must have at most %d bytes", ErrInvalid, run.MaxModelBytes)
		}
		draft.Model = &model
	}
	if draft.Thinking != nil && !run.ValidThinking(*draft.Thinking) {
		return fmt.Errorf("%w: invalid thinking", ErrInvalid)
	}
	if draft.EnabledTools != nil && !run.ValidBuiltinTools(*draft.EnabledTools) {
		return fmt.Errorf("%w: invalid enabledTools", ErrInvalid)
	}
	if draft.EnabledPlugins != nil {
		plugins, err := normalizePlugins(*draft.EnabledPlugins)
		if err != nil {
			return err
		}
		draft.EnabledPlugins = &plugins
	}
	if draft.MCPServers != nil && !mcpconfig.ValidSelection(*draft.MCPServers) {
		return fmt.Errorf("%w: invalid mcpServers", ErrInvalid)
	}
	return nil
}

func normalizePlugins(selection []string) ([]string, error) {
	plugins := make([]string, 0, len(run.BuiltinPlugins))
	for _, plugin := range selection {
		if !slices.Contains(run.BuiltinPlugins, plugin) {
			return nil, fmt.Errorf("%w: invalid enabledPlugins", ErrInvalid)
		}
		if !slices.Contains(plugins, plugin) {
			plugins = append(plugins, plugin)
		}
	}
	return plugins, nil
}

func stringValue(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}

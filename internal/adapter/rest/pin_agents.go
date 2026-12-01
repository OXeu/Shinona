package rest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/OXeu/shinona/internal/adapter/a2a"
	"github.com/OXeu/shinona/internal/adapter/webhook"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/mcpconfig"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

// PinAgentServices enables Pin Agent routes and session defaults. Store is required.
type PinAgentServices struct {
	Store    pinagent.AgentStore
	A2A      *a2a.Service
	Webhooks *webhook.Service
}

func (r *handler) registerPinAgentRoutes(api *gin.RouterGroup) {
	api.GET("/pin-agents", read(r.listPinAgents))
	api.POST("/pin-agents", endpoint(http.StatusCreated, true, r.createPinAgent))
	api.GET("/pin-agents/:id", endpoint(http.StatusOK, false, r.getPinAgent))
	api.PATCH("/pin-agents/:id", endpoint(http.StatusOK, true, r.updatePinAgent))
	api.DELETE("/pin-agents/:id", command(false, r.deletePinAgent))
	if r.pinAgents.A2A != nil {
		r.registerA2ARoutes(api)
	}
	if r.pinAgents.Webhooks != nil {
		r.registerWebhookRoutes(api)
	}
}

type pinAgentResponse struct {
	ID             string    `json:"id"`
	SessionID      string    `json:"sessionId"`
	ProjectID      *string   `json:"projectId"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	SystemPrompt   string    `json:"systemPrompt"`
	Model          string    `json:"model"`
	Thinking       string    `json:"thinking"`
	EnabledTools   []string  `json:"enabledTools"`
	EnabledPlugins []string  `json:"enabledPlugins"`
	MCPServers     []string  `json:"mcpServers"`
	CardURL        string    `json:"cardUrl"`
	A2AEndpointURL string    `json:"a2aEndpointUrl"`
	Active         bool      `json:"active"`
	Unread         bool      `json:"unread"`
	TurnCount      int       `json:"turnCount"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

func (r *handler) publicPinAgent(agent pinagent.Agent) pinAgentResponse {
	var projectID *string
	if agent.ProjectID != "" {
		projectID = &agent.ProjectID
	}
	var cardURL, endpointURL string
	if r.pinAgents.A2A != nil {
		cardURL, endpointURL = r.pinAgents.A2A.AccessURLs(agent.ID)
	}
	return pinAgentResponse{
		ID: agent.ID, SessionID: agent.SessionID, ProjectID: projectID, Name: agent.Name, Description: agent.Description,
		SystemPrompt: agent.SystemPrompt, Model: agent.Model, Thinking: agent.Thinking,
		EnabledTools: nonNilSlice(agent.EnabledTools), EnabledPlugins: nonNilSlice(agent.EnabledPlugins),
		MCPServers: nonNilSlice(agent.MCPServers),
		CardURL:    cardURL, A2AEndpointURL: endpointURL, Active: agent.Active, Unread: agent.Unread, TurnCount: agent.TurnCount,
		CreatedAt: agent.CreatedAt, UpdatedAt: agent.UpdatedAt,
	}
}

type pinAgentListResponse struct {
	PinAgents []pinAgentResponse `json:"pinAgents"`
}

type pinAgentEnvelope struct {
	PinAgent pinAgentResponse `json:"pinAgent"`
}

type createdPinAgentResponse struct {
	pinAgentEnvelope
	A2AToken string `json:"a2aToken"`
}

type pinAgentInput struct {
	resourceID
	pinagent.AgentDraft
	ProjectID json.RawMessage `json:"projectId"`
}

func (p pinAgentInput) draft() (pinagent.AgentDraft, error) {
	draft := p.AgentDraft
	if p.ProjectID != nil {
		// An explicit null clears the project. Omitting it leaves the project unchanged.
		var id string
		if err := json.Unmarshal(p.ProjectID, &id); err != nil {
			return pinagent.AgentDraft{}, fmt.Errorf("%w: projectId must be a string or null", pinagent.ErrInvalid)
		}
		draft.ProjectID = &id
	}
	if err := validatePinAgentDraft(&draft); err != nil {
		return pinagent.AgentDraft{}, err
	}
	return draft, nil
}

func validatePinAgentDraft(draft *pinagent.AgentDraft) error {
	if draft.Name != nil && (strings.TrimSpace(*draft.Name) == "" || utf8.RuneCountInString(*draft.Name) > 80) {
		return fmt.Errorf("%w: name must have 1 to 80 characters", pinagent.ErrInvalid)
	}
	if draft.SystemPrompt != nil && utf8.RuneCountInString(*draft.SystemPrompt) > 16_000 {
		return fmt.Errorf("%w: systemPrompt must have at most 16000 characters", pinagent.ErrInvalid)
	}
	if draft.Model != nil {
		model := strings.TrimSpace(*draft.Model)
		if len(model) > run.MaxModelBytes {
			return fmt.Errorf("%w: model must have at most %d bytes", pinagent.ErrInvalid, run.MaxModelBytes)
		}
		draft.Model = &model
	}
	if draft.Thinking != nil && !run.ValidThinking(*draft.Thinking) {
		return fmt.Errorf("%w: invalid thinking", pinagent.ErrInvalid)
	}
	if draft.EnabledTools != nil && !run.ValidBuiltinTools(*draft.EnabledTools) {
		return fmt.Errorf("%w: invalid enabledTools", pinagent.ErrInvalid)
	}
	if draft.EnabledPlugins != nil {
		plugins, err := normalizePinAgentPlugins(*draft.EnabledPlugins)
		if err != nil {
			return err
		}
		draft.EnabledPlugins = &plugins
	}
	if draft.MCPServers != nil && !mcpconfig.ValidSelection(*draft.MCPServers) {
		return fmt.Errorf("%w: invalid mcpServers", pinagent.ErrInvalid)
	}
	return nil
}

func normalizePinAgentPlugins(selection []string) ([]string, error) {
	plugins := make([]string, 0, len(run.BuiltinPlugins))
	for _, plugin := range selection {
		if !slices.Contains(run.BuiltinPlugins, plugin) {
			return nil, fmt.Errorf("%w: invalid enabledPlugins", pinagent.ErrInvalid)
		}
		if !slices.Contains(plugins, plugin) {
			plugins = append(plugins, plugin)
		}
	}
	return plugins, nil
}

func (r *handler) listPinAgents(ctx context.Context) (pinAgentListResponse, error) {
	agents, err := r.pinAgents.Store.ListPinAgents(ctx, auth.CurrentUser(ctx).ID)
	if err != nil {
		return pinAgentListResponse{}, r.apiError(err)
	}
	result := pinAgentListResponse{PinAgents: make([]pinAgentResponse, len(agents))}
	for i, agent := range agents {
		result.PinAgents[i] = r.publicPinAgent(agent)
	}
	return result, nil
}

func (r *handler) createPinAgent(ctx context.Context, input pinAgentInput) (createdPinAgentResponse, error) {
	draft, err := input.draft()
	if err != nil {
		return createdPinAgentResponse{}, r.apiError(err)
	}
	if draft.Name == nil {
		return createdPinAgentResponse{}, r.apiError(fmt.Errorf("%w: name is required", pinagent.ErrInvalid))
	}
	raw, hash := pinagent.GenerateToken("a2a_")
	agent := pinagent.Agent{
		ID: uuid.NewString(), OwnerID: auth.CurrentUser(ctx).ID, SessionID: uuid.NewString(),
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
	created, err := r.pinAgents.Store.CreatePinAgent(ctx, agent)
	if err != nil {
		return createdPinAgentResponse{}, r.apiError(err)
	}
	return createdPinAgentResponse{pinAgentEnvelope{r.publicPinAgent(created)}, raw}, nil
}

func (r *handler) getPinAgent(ctx context.Context, args resourceID) (pinAgentEnvelope, error) {
	agent, err := r.pinAgents.Store.GetPinAgent(ctx, auth.CurrentUser(ctx).ID, args.ID)
	return pinAgentEnvelope{r.publicPinAgent(agent)}, r.apiError(err)
}

func (r *handler) updatePinAgent(ctx context.Context, input pinAgentInput) (pinAgentEnvelope, error) {
	draft, err := input.draft()
	if err != nil {
		return pinAgentEnvelope{}, r.apiError(err)
	}
	agent, err := r.pinAgents.Store.UpdatePinAgent(ctx, auth.CurrentUser(ctx).ID, input.ID, draft)
	return pinAgentEnvelope{r.publicPinAgent(agent)}, r.apiError(err)
}

func (r *handler) deletePinAgent(ctx context.Context, args resourceID) error {
	owner := auth.CurrentUser(ctx).ID
	agent, lookupErr := r.pinAgents.Store.GetPinAgent(ctx, owner, args.ID)
	if lookupErr != nil && !errors.Is(lookupErr, pinagent.ErrNotFound) {
		return r.apiError(lookupErr)
	}
	// Older versions could archive the backing session of a Pin Agent that can still be deleted by ID.
	if err := r.pinAgents.Store.DeletePinAgent(ctx, owner, args.ID); err != nil {
		return r.apiError(err)
	}
	if lookupErr == nil {
		r.service.CloseSessionTerminals(ctx, owner, agent.ProjectID, agent.SessionID)
	}
	return nil
}

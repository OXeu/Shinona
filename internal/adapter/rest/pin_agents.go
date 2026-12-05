package rest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/a2a"
	"github.com/OXeu/shinona/internal/adapter/chatops"
	"github.com/OXeu/shinona/internal/adapter/notify"
	"github.com/OXeu/shinona/internal/adapter/schedule"
	"github.com/OXeu/shinona/internal/adapter/webhook"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/pinagent"
)

// PinAgentServices enables Pin Agent routes and session defaults.
type PinAgentServices struct {
	Agents        pinagent.Service
	A2A           *a2a.Service
	Webhooks      *webhook.Service
	Schedules     *schedule.Service
	Notifications *notify.Service
	ChatOps       *chatops.Service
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
	if r.pinAgents.Schedules != nil {
		r.registerScheduleRoutes(api)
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
	A2AToken string           `json:"a2aToken"`
	Project  *projectResponse `json:"project,omitempty"`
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
	return draft, nil
}

func (r *handler) listPinAgents(ctx context.Context) (pinAgentListResponse, error) {
	agents, err := r.pinAgents.Agents.List(ctx, auth.CurrentUser(ctx).ID)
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
	created, raw, err := r.pinAgents.Agents.Create(ctx, auth.CurrentUser(ctx).ID, draft)
	if err != nil {
		return createdPinAgentResponse{}, r.apiError(err)
	}
	result := createdPinAgentResponse{pinAgentEnvelope: pinAgentEnvelope{r.publicPinAgent(created)}, A2AToken: raw}
	if created.NewProjectName != "" {
		result.Project = &projectResponse{ID: created.ProjectID, Name: created.NewProjectName}
	}
	return result, nil
}

func (r *handler) getPinAgent(ctx context.Context, args resourceID) (pinAgentEnvelope, error) {
	agent, err := r.pinAgents.Agents.Get(ctx, auth.CurrentUser(ctx).ID, args.ID)
	return pinAgentEnvelope{r.publicPinAgent(agent)}, r.apiError(err)
}

func (r *handler) updatePinAgent(ctx context.Context, input pinAgentInput) (pinAgentEnvelope, error) {
	draft, err := input.draft()
	if err != nil {
		return pinAgentEnvelope{}, r.apiError(err)
	}
	agent, err := r.pinAgents.Agents.Update(ctx, auth.CurrentUser(ctx).ID, input.ID, draft)
	return pinAgentEnvelope{r.publicPinAgent(agent)}, r.apiError(err)
}

func (r *handler) deletePinAgent(ctx context.Context, args resourceID) error {
	owner := auth.CurrentUser(ctx).ID
	agent, lookupErr := r.pinAgents.Agents.Get(ctx, owner, args.ID)
	if lookupErr != nil && !errors.Is(lookupErr, pinagent.ErrNotFound) {
		return r.apiError(lookupErr)
	}
	// Older versions could archive the backing session of a Pin Agent that can still be deleted by ID.
	if err := r.pinAgents.Agents.Delete(ctx, owner, args.ID); err != nil {
		return r.apiError(err)
	}
	if lookupErr == nil {
		r.service.CloseSessionTerminals(ctx, owner, agent.ProjectID, agent.SessionID)
	}
	return nil
}

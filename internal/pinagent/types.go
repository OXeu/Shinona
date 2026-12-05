// Package pinagent defines persistent agents and their A2A, webhook, and automation records.
package pinagent

import (
	"errors"
	"slices"
	"time"

	"github.com/OXeu/shinona/internal/run"
)

var (
	ErrNotFound     = errors.New("pin agent resource not found")
	ErrInvalid      = errors.New("invalid pin agent resource")
	ErrConflict     = errors.New("pin agent resource already exists")
	ErrDisabled     = errors.New("pin agent feature is disabled")
	ErrExpired      = errors.New("webhook has expired")
	ErrUnauthorized = errors.New("pin agent request is unauthorized")
	ErrBusy         = errors.New("pin agent session has active turns")
	ErrLoopDetected = errors.New("A2A call loop detected")
	ErrRemoteFailed = errors.New("remote A2A request failed")
)

type Agent struct {
	ID             string    `json:"id"`
	OwnerID        string    `json:"ownerId"`
	SessionID      string    `json:"sessionId"`
	ProjectID      string    `json:"projectId"`
	NewProjectName string    `json:"-"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	SystemPrompt   string    `json:"systemPrompt"`
	Model          string    `json:"model"`
	Thinking       string    `json:"thinking"`
	EnabledTools   []string  `json:"enabledTools"`
	EnabledPlugins []string  `json:"enabledPlugins"`
	MCPServers     []string  `json:"mcpServers"`
	A2ATokenHash   string    `json:"-"`
	Active         bool      `json:"active"`
	Unread         bool      `json:"unread"`
	TurnCount      int       `json:"turnCount"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

func (a Agent) HasPlugin(name string) bool {
	return slices.Contains(a.EnabledPlugins, name)
}

func (a Agent) RunOptions() run.Options {
	return run.Options{
		CustomTools: true, Tools: slices.Clone(a.EnabledTools), MCPServers: slices.Clone(a.MCPServers),
		ArrowJS: a.HasPlugin(run.PluginArrowJS), A2A: a.HasPlugin(run.PluginA2A), Webhook: a.HasPlugin(run.PluginWebhook),
		Schedule: a.HasPlugin(run.PluginSchedule), Notify: a.HasPlugin(run.PluginNotify),
		SystemPrompt: a.SystemPrompt, Model: a.Model, Thinking: a.Thinking, Permission: run.Workspace,
	}
}

type AgentDraft struct {
	Name           *string   `json:"name,omitempty"`
	Description    *string   `json:"description,omitempty"`
	ProjectID      *string   `json:"projectId,omitempty"`
	CreateProject  bool      `json:"createProject,omitempty"`
	ProjectName    *string   `json:"projectName,omitempty"`
	SystemPrompt   *string   `json:"systemPrompt,omitempty"`
	Model          *string   `json:"model,omitempty"`
	Thinking       *string   `json:"thinking,omitempty"`
	EnabledTools   *[]string `json:"enabledTools,omitempty"`
	EnabledPlugins *[]string `json:"enabledPlugins,omitempty"`
	MCPServers     *[]string `json:"mcpServers,omitempty"`
}

type A2APeer struct {
	ID           string    `json:"id"`
	OwnerID      string    `json:"ownerId"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	CardURL      string    `json:"cardUrl"`
	Endpoint     string    `json:"endpoint"`
	AuthToken    string    `json:"-"`
	HasAuthToken bool      `json:"hasAuthToken"`
	Enabled      bool      `json:"enabled"`
	LastError    string    `json:"lastError"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

type A2ATask struct {
	ID           string    `json:"id"`
	OwnerID      string    `json:"ownerId"`
	PinAgentID   string    `json:"pinAgentId"`
	Direction    string    `json:"direction"`
	TargetKind   string    `json:"targetKind"`
	TargetID     string    `json:"targetId"`
	TargetName   string    `json:"targetName"`
	RemoteTaskID string    `json:"remoteTaskId"`
	RunID        string    `json:"runId"`
	State        string    `json:"state"`
	RequestText  string    `json:"requestText"`
	ReplyText    string    `json:"replyText"`
	ErrorText    string    `json:"errorText"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

type Webhook struct {
	ID              string     `json:"id"`
	OwnerID         string     `json:"ownerId"`
	PinAgentID      string     `json:"pinAgentId"`
	Name            string     `json:"name"`
	TokenHash       string     `json:"-"`
	SecretMode      string     `json:"secretMode"`
	Secret          string     `json:"-"`
	TimeoutSeconds  int64      `json:"timeoutSeconds"`
	ExpiresAt       *time.Time `json:"expiresAt,omitempty"`
	MaxCalls        int64      `json:"maxCalls"`
	CallCount       int64      `json:"callCount"`
	LastTriggeredAt *time.Time `json:"lastTriggeredAt,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
	UpdatedAt       time.Time  `json:"updatedAt"`
}

type WebhookConsumeResult struct {
	Webhook       Webhook
	Destroyed     bool
	DestroyReason string // "expired", "call_limit_reached", or empty.
}

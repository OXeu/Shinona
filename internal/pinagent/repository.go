package pinagent

import (
	"context"
	"time"
)

type AgentStore interface {
	ListPinAgents(ctx context.Context, ownerID string) ([]Agent, error)
	GetPinAgent(ctx context.Context, ownerID, id string) (Agent, error)
	GetPinAgentBySession(ctx context.Context, ownerID, sessionID string) (Agent, error)
	CreatePinAgent(ctx context.Context, agent Agent) (Agent, error)
	UpdatePinAgent(ctx context.Context, ownerID, id string, draft AgentDraft) (Agent, error)
	RotatePinAgentA2AToken(ctx context.Context, ownerID, id, tokenHash string) (Agent, error)
	DeletePinAgent(ctx context.Context, ownerID, id string) error
}

type TargetStore interface {
	ListA2ATargetAgentIDs(ctx context.Context, ownerID, sourceAgentID string) ([]string, error)
	SetA2ATargetAgent(ctx context.Context, ownerID, sourceAgentID, targetAgentID string, enabled bool) error
}

type PeerStore interface {
	ListA2APeers(ctx context.Context, ownerID string) ([]A2APeer, error)
	GetA2APeer(ctx context.Context, ownerID, id string) (A2APeer, error)
	CreateA2APeer(ctx context.Context, peer A2APeer) (A2APeer, error)
	UpdateA2APeer(ctx context.Context, peer A2APeer) (A2APeer, error)
	DeleteA2APeer(ctx context.Context, ownerID, id string) error
}

type TaskStore interface {
	CreateA2ATask(ctx context.Context, task A2ATask) (A2ATask, error)
	GetA2ATask(ctx context.Context, ownerID, id string) (A2ATask, error)
	UpdateA2ATask(ctx context.Context, task A2ATask) (A2ATask, error)
	ListA2ATasks(ctx context.Context, ownerID, pinAgentID string, limit int) ([]A2ATask, error)
	ListPendingA2ATasks(ctx context.Context) ([]A2ATask, error)
}

type WebhookStore interface {
	ListWebhooks(ctx context.Context, ownerID, pinAgentID string) ([]Webhook, error)
	GetWebhook(ctx context.Context, ownerID, id string) (Webhook, error)
	GetWebhookByTokenHash(ctx context.Context, tokenHash string) (Webhook, error)
	CreateWebhook(ctx context.Context, webhook Webhook) (Webhook, error)
	UpdateWebhook(ctx context.Context, webhook Webhook) (Webhook, error)
	RotateWebhook(ctx context.Context, ownerID, id, tokenHash, secret string) (Webhook, error)
	DeleteWebhook(ctx context.Context, ownerID, id string) error
	ConsumeWebhookCall(ctx context.Context, tokenHash string, now time.Time) (WebhookConsumeResult, error)
	SweepExpiredWebhooks(ctx context.Context, now time.Time, limit int) ([]Webhook, error)
}

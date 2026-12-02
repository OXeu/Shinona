package pinagent

import (
	"context"
	"time"
)

type ChatOpsStore interface {
	ListChatOpsChannels(ctx context.Context, ownerID, pinAgentID string) ([]ChatOpsChannel, error)
	ListEnabledLongPollChatOps(ctx context.Context) ([]ChatOpsChannel, error)
	GetChatOpsChannel(ctx context.Context, ownerID, id string) (ChatOpsChannel, error)
	GetChatOpsChannelByTokenHash(ctx context.Context, tokenHash string) (ChatOpsChannel, error)
	CreateChatOpsChannel(ctx context.Context, ch ChatOpsChannel) (ChatOpsChannel, error)
	// UpdateChatOpsChannel preserves the channel's owner, pin agent, and token hash.
	UpdateChatOpsChannel(ctx context.Context, ch ChatOpsChannel) (ChatOpsChannel, error)
	RotateChatOpsToken(ctx context.Context, ownerID, id, tokenHash string) (ChatOpsChannel, error)
	DeleteChatOpsChannel(ctx context.Context, ownerID, id string) error
}

type WebPushStore interface {
	ListWebPushSubscriptions(ctx context.Context, ownerID string) ([]WebPushSubscription, error)
	// UpsertWebPushSubscription refreshes keys and user agent for the owner's endpoint, preserving its ID and usage history.
	UpsertWebPushSubscription(ctx context.Context, sub WebPushSubscription) (WebPushSubscription, error)
	DeleteWebPushSubscription(ctx context.Context, ownerID, endpoint string) error
	DeleteWebPushSubscriptionByID(ctx context.Context, ownerID, id string) error
	TouchWebPushSubscription(ctx context.Context, ownerID, id string, usedAt time.Time) error
}

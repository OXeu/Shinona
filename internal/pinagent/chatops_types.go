package pinagent

import "time"

type ChatOpsChannel struct {
	ID                 string     `json:"id"`
	OwnerID            string     `json:"ownerId"`
	PinAgentID         string     `json:"pinAgentId"`
	Name               string     `json:"name"`
	Provider           string     `json:"provider"`      // "telegram", "feishu", or "slack".
	TransportMode      string     `json:"transportMode"` // "webhook" or "long_poll".
	TokenHash          string     `json:"-"`
	BotToken           string     `json:"-"`
	HasBotToken        bool       `json:"hasBotToken"`
	SigningSecret      string     `json:"-"`
	HasSigningSecret   bool       `json:"hasSigningSecret"`
	AppID              string     `json:"appId"` // Optional (e.g. Feishu App ID).
	AllowedUsers       []string   `json:"allowedUsers"`
	AllowedChats       []string   `json:"allowedChats"`
	AdminUsers         []string   `json:"adminUsers"`
	PermissionOverride string     `json:"permissionOverride"` // "READ_ONLY" or "WORKSPACE".
	Enabled            bool       `json:"enabled"`
	PollOffset         int64      `json:"pollOffset"`
	LastError          string     `json:"lastError"`
	LastMessageAt      *time.Time `json:"lastMessageAt,omitempty"`
	CreatedAt          time.Time  `json:"createdAt"`
	UpdatedAt          time.Time  `json:"updatedAt"`
}

type WebPushSubscription struct {
	ID         string     `json:"id"`
	OwnerID    string     `json:"ownerId"`
	Endpoint   string     `json:"endpoint"`
	P256DH     string     `json:"-"`
	Auth       string     `json:"-"`
	UserAgent  string     `json:"userAgent"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
	UpdatedAt  time.Time  `json:"updatedAt"`
}

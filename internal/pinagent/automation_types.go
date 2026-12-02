package pinagent

import "time"

type Schedule struct {
	ID             string     `json:"id"`
	OwnerID        string     `json:"ownerId"`
	PinAgentID     string     `json:"pinAgentId"`
	Name           string     `json:"name"`
	Prompt         string     `json:"prompt"`
	Kind           string     `json:"kind"` // "cron" or "once".
	CronExpr       string     `json:"cronExpr"`
	Timezone       string     `json:"timezone"`
	RunAt          *time.Time `json:"runAt,omitempty"`
	SessionMode    string     `json:"sessionMode"`   // "main" or "isolated".
	OverlapPolicy  string     `json:"overlapPolicy"` // "skip" or "queue".
	Enabled        bool       `json:"enabled"`
	TimeoutSeconds int64      `json:"timeoutSeconds"`
	ExpiresAt      *time.Time `json:"expiresAt,omitempty"`
	MaxRuns        int64      `json:"maxRuns"`
	RunCount       int64      `json:"runCount"`
	NextRunAt      *time.Time `json:"nextRunAt,omitempty"`
	LastRunAt      *time.Time `json:"lastRunAt,omitempty"`
	LastStatus     string     `json:"lastStatus"`
	LastError      string     `json:"lastError"`
	NotifyMode     string     `json:"notifyMode"` // "always", "on_error", "agent", or "silent".
	NotifyChannels []string   `json:"notifyChannels"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
}

type ScheduleRun struct {
	ID         string     `json:"id"`
	OwnerID    string     `json:"ownerId"`
	PinAgentID string     `json:"pinAgentId"`
	ScheduleID string     `json:"scheduleId"`
	SessionID  string     `json:"sessionId,omitempty"`
	RunID      string     `json:"runId,omitempty"`
	Trigger    string     `json:"trigger"` // "scheduled" or "manual".
	Status     string     `json:"status"`  // "queued", "skipped", "succeeded", "failed", or "silenced".
	Summary    string     `json:"summary"`
	ErrorText  string     `json:"errorText"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
}

type NotificationChannel struct {
	ID         string     `json:"id"`
	OwnerID    string     `json:"ownerId"`
	Name       string     `json:"name"`
	Kind       string     `json:"kind"` // "webhook", "feishu", "telegram", "slack", "discord". Reserved "email_smtp" and "email_resend".
	Endpoint   string     `json:"endpoint"`
	Secret     string     `json:"-"`
	HasSecret  bool       `json:"hasSecret"`
	Target     string     `json:"target"`
	Enabled    bool       `json:"enabled"`
	LastError  string     `json:"lastError"`
	LastSentAt *time.Time `json:"lastSentAt,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
	UpdatedAt  time.Time  `json:"updatedAt"`
}

type Notification struct {
	ID             string     `json:"id"`
	OwnerID        string     `json:"ownerId"`
	PinAgentID     string     `json:"pinAgentId,omitempty"`
	SessionID      string     `json:"sessionId,omitempty"`
	ScheduleID     string     `json:"scheduleId,omitempty"`
	ScheduleRunID  string     `json:"scheduleRunId,omitempty"`
	Severity       string     `json:"severity"` // "info", "warn", or "urgent".
	Title          string     `json:"title"`
	Body           string     `json:"body"`
	Source         string     `json:"source"` // "agent", "schedule", "webhook", "a2a", or "system".
	Channels       []string   `json:"channels"`
	DeliveryStatus string     `json:"deliveryStatus"`
	Silenced       bool       `json:"silenced"`
	ReadAt         *time.Time `json:"readAt,omitempty"`
	CreatedAt      time.Time  `json:"createdAt"`
}

type NotificationPreferences struct {
	OwnerID             string    `json:"ownerId"`
	QuietHoursEnabled   bool      `json:"quietHoursEnabled"`
	QuietStart          string    `json:"quietStart"`
	QuietEnd            string    `json:"quietEnd"`
	Timezone            string    `json:"timezone"`
	MinExternalSeverity string    `json:"minExternalSeverity"`
	UpdatedAt           time.Time `json:"updatedAt"`
}

package sqlstore

import (
	"time"

	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

type row struct {
	ID               string `gorm:"primaryKey"`
	OwnerID          string
	SessionID        string
	ProjectID        string `gorm:"->;-:migration"`
	RetryOf          string
	Sequence         int
	Policy           sandbox.Policy
	Backend          string
	Prompt           string                `gorm:"not null"`
	Payload          run.Payload           `gorm:"serializer:json"`
	Steering         []run.SteeringMessage `gorm:"serializer:json"`
	Parts            []run.TurnPart        `gorm:"serializer:json"`
	AgentMessages    []byte
	CompactedContext []byte
	ContextTokens    int
	ContextWindow    int
	TokenUsage       *run.TokenUsage  `gorm:"serializer:json"`
	LiveContext      run.ContextUsage `gorm:"column:live_context;<-:update;serializer:json"`
	Status           run.Status       `gorm:"not null;index:idx_runs_queue,priority:1;index:idx_runs_session_status_sequence,priority:2"`
	Output           string
	CreatedAt        time.Time `gorm:"not null;index:idx_runs_queue,priority:2"`
	StartedAt        *time.Time
	UpdatedAt        time.Time `gorm:"not null"`
	RevertedAt       *time.Time
	StepIndex        int
	Checkpoint       *run.StepCheckpoint `gorm:"-"`
	LeaseOwner       string
	LeaseExpiresAt   *time.Time
	StopRequestedAt  *time.Time
	LiveRevision     int64
}

func (row) TableName() string { return "runs" }

var _ run.WorkerRepository = (*ConversationStore)(nil)

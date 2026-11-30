package run

import (
	"context"
	"fmt"
	"time"
)

type StepCheckpoint struct {
	StepIndex        int
	AgentMessages    []byte
	CompactedContext []byte
	Parts            []TurnPart
	ContextTokens    int
	ContextWindow    int
	TokenUsage       *TokenUsage
}

type SteeringRepository interface {
	EnqueueSteering(ctx context.Context, ownerID, sessionID, runID string, message SteeringMessage, now time.Time) error
	TakeSteering(ctx context.Context, ownerID, sessionID, runID, messageID string) (PendingDraft, error)
	QueueSteering(ctx context.Context, item Run, messageID string) error
	SteerQueued(ctx context.Context, ownerID, sessionID, queuedTurnID, targetRunID string, now time.Time) error
	DrainSteering(ctx context.Context, runID string) ([]string, error)
	ListSteering(ctx context.Context, runID string) ([]SteeringMessage, error)
}

type RunControlRepository interface {
	RequestStop(ctx context.Context, ownerID, sessionID, turnID string, now time.Time) error
	StopRequested(ctx context.Context, runID string) (bool, error)
	RunningTurnState(ctx context.Context, ownerID, sessionID string) (turnID string, revision string, err error)
	StopAccountRuns(ctx context.Context, ownerID string, now time.Time) error
}

type StepStore interface {
	ClaimStep(ctx context.Context, targetRunID, leaseOwner string, now time.Time, leaseTTL time.Duration) (*Run, error)
	RenewLease(ctx context.Context, runID, leaseOwner string, expiresAt time.Time) (bool, error)
	SaveLiveProgress(ctx context.Context, runID, leaseOwner string, parts []TurnPart, usage ContextUsage) error
	SaveStepCheckpoint(ctx context.Context, runID, leaseOwner string, checkpoint StepCheckpoint) error
	YieldStep(ctx context.Context, runID, leaseOwner string, nextStep int) error
	CompleteStep(ctx context.Context, runID, leaseOwner string, completion Completion) error
	SweepExpiredLeases(ctx context.Context, now time.Time, limit int) ([]Run, error)
	NextEligibleRun(ctx context.Context, ownerID, sessionID string) (*Run, error)
}

type ProjectLockRepository interface {
	AcquireProjectLock(ctx context.Context, ownerID, projectID, lockOwner string, now time.Time, ttl time.Duration) (bool, error)
	ReleaseProjectLock(ctx context.Context, ownerID, projectID, lockOwner string) error
}

func (r Run) DatabaseRevision() string {
	return fmt.Sprintf("db:%s:%d", r.ID, r.LiveRevision)
}

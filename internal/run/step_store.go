package run

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var ErrPendingSteering = errors.New("steering arrived before the turn finished")

type StepCheckpoint struct {
	StepIndex        int
	AgentMessages    []byte
	CompactedContext []byte
	Parts            []TurnPart
	ContextTokens    int
	ContextWindow    int
	TokenUsage       *TokenUsage
}

// Result returns the durable portion of the turn at a step boundary.
func (c StepCheckpoint) Result() Result {
	return Result{
		Parts: c.Parts, AgentMessages: c.AgentMessages, CompactedContext: c.CompactedContext,
		ContextTokens: c.ContextTokens, ContextWindow: c.ContextWindow, TokenUsage: c.TokenUsage,
	}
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
	// ClaimStep claims a queued session head. With a lease owner and a positive
	// TTL, it can also resume a running head with no active lease or pending
	// stop request. An unexpired exclusive project sandbox lock blocks either claim.
	ClaimStep(ctx context.Context, targetRunID, leaseOwner string, now time.Time, leaseTTL time.Duration) (*Run, error)
	RenewLease(ctx context.Context, runID, leaseOwner string, expiresAt time.Time) (bool, error)
	SaveLiveProgress(ctx context.Context, runID, leaseOwner string, parts []TurnPart, usage ContextUsage) error
	SaveStepCheckpoint(ctx context.Context, runID, leaseOwner string, checkpoint StepCheckpoint) error
	YieldStep(ctx context.Context, runID, leaseOwner string, nextStep int) error
	CompleteStep(ctx context.Context, runID, leaseOwner string, completion Completion) error
	SweepExpiredLeases(ctx context.Context, now time.Time, limit int) ([]Run, error)
	NextEligibleRun(ctx context.Context, ownerID, sessionID string) (*Run, error)
	// ListEligibleRuns finds queued and resumable running heads under the same
	// eligibility rules as a leased claim, including runs whose events were lost.
	ListEligibleRuns(ctx context.Context, now time.Time, limit int) ([]Run, error)
}

type ProjectLockRepository interface {
	AcquireProjectLock(ctx context.Context, ownerID, projectID, lockOwner string, now time.Time, ttl time.Duration) (bool, error)
	ReleaseProjectLock(ctx context.Context, ownerID, projectID, lockOwner string) error
}

func (r Run) DatabaseRevision() string {
	return fmt.Sprintf("db:%s:%d", r.ID, r.LiveRevision)
}

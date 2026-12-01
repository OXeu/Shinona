// Package run owns agent sessions, turns, and their execution lifecycle.
package run

import (
	"context"
	"errors"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

type Status string

const (
	Queued    Status = "QUEUED"
	Running   Status = "RUNNING"
	Succeeded Status = "SUCCEEDED"
	Failed    Status = "FAILED"
	Stopped   Status = "STOPPED"
)

func (s Status) Completed() bool {
	return s == Succeeded || s == Failed || s == Stopped
}

const (
	MaxPromptCharacters = 8_000
	DefaultSessionTitle = "New session"
	recentSessionLimit  = 30
)

var (
	ErrInvalidPrompt  = errors.New("enter a prompt between 1 and 8,000 characters")
	ErrInvalidTitle   = errors.New("enter a title between 1 and 80 characters")
	ErrSession        = errors.New("session not found")
	ErrActiveRun      = errors.New("this session already has an active turn")
	ErrHistoryChanged = errors.New("the conversation changed before it could be reverted")
	ErrRetryTurn      = errors.New("only the latest failed turn can be retried")
	ErrPolicy         = sandbox.ErrPolicy
	ErrModelResponse  = errors.New("the model did not return a final response")
	ErrModelIdle      = errors.New("the model endpoint stopped sending response data")
	ErrModelConfig    = errors.New("set a model endpoint, API key, and default model for this account")
)

type Session struct {
	ID          string
	OwnerID     string
	ProjectID   string
	Title       string
	CustomTitle bool
	TurnCount   int
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Pinned      bool
	Active      bool
	Unread      bool
}

func (s Session) TitleAfterAppend(firstTitle string) string {
	if s.TurnCount == 0 && !s.CustomTitle {
		return firstTitle
	}
	return s.Title
}

func (s Session) TitleAfterRemoval(remaining int) string {
	if remaining == 0 && !s.CustomTitle {
		return DefaultSessionTitle
	}
	return s.Title
}

// CheckRetry validates the visible turn against a session read in the same transaction.
func (s Session) CheckRetry(sequence int, status Status) error {
	if sequence != s.TurnCount || status != Failed {
		return ErrRetryTurn
	}
	return nil
}

type SessionListSnapshot struct {
	Revision int64
	Projects []Project
	Sessions []Session
}

type SessionChanges struct {
	Title  *string
	Pinned *bool
}

const TranscriptPageSize = 30
const MaxKnownTranscriptTurns = 64
const maxActiveSessionTurns = 8

func CheckTurnAdmission(active int64, queue bool) error {
	if active < TurnAdmissionLimit(queue) {
		return nil
	}
	if !queue {
		return ErrActiveRun
	}
	return ErrQueueFull
}

func TurnAdmissionLimit(queue bool) int64 {
	if queue {
		return maxActiveSessionTurns
	}
	return 1
}

const MaxTranscriptExportTurns = 5000

var ErrTranscriptExportLimit = errors.New("the transcript is too large for an unpaged response")

// TranscriptState contains the session summary and the visible transcript head.
// Completed turns are immutable, and a revert removes a suffix of them.
type TranscriptState struct {
	Session Session
	HeadID  string
	Sync    *TranscriptSyncState
}

func (t TranscriptState) CheckRevert(expectedHeadID string) error {
	if t.Session.Active {
		return ErrActiveRun
	}
	if t.HeadID == "" || t.HeadID != expectedHeadID {
		return ErrHistoryChanged
	}
	return nil
}

// TranscriptSyncState holds metadata read with the latest transcript snapshot.
type TranscriptSyncState struct {
	SnapshotRevision int64 `json:"-"`
	ReadThrough      int
	QueuedCount      int
	RunningCount     int
	ActiveSeqSum     int
	RunningID        string
	LiveRevision     int64
	SavedPolicy      sandbox.Policy
	HasPersonalSSH   bool
}

func (s TranscriptSyncState) DatabaseRevision() string {
	if s.RunningID == "" {
		return ""
	}
	return (Run{ID: s.RunningID, LiveRevision: s.LiveRevision}).DatabaseRevision()
}

type Transcript struct {
	TranscriptState
	Turns              []Run
	NextBeforeSequence int
	EarlierTurn        *Run // Most recent started turn, when it falls before the latest page.
	RunningRevision    string
}

type TurnVersion struct {
	ID        string
	UpdatedAt time.Time
	Status    Status
}

func (v TurnVersion) NeedsSync(known map[string]TurnVersion, skipRunningID string) bool {
	previous, ok := known[v.ID]
	if !ok || v.Status != previous.Status || !SameInstant(v.UpdatedAt, previous.UpdatedAt) {
		return true
	}
	return v.Status == Running && (skipRunningID == "" || v.ID != skipRunningID)
}

func SameInstant(left, right time.Time) bool {
	difference := left.Sub(right)
	if difference < 0 {
		difference = -difference
	}
	return difference <= InstantPrecision
}

const InstantPrecision = time.Microsecond

type TranscriptSyncQuery struct {
	Known              map[string]TurnVersion
	IncludeEarlierTurn bool
	RunningRevision    string
}

type TranscriptUpdateQuery struct {
	Known               map[string]TurnVersion
	IncludeEarlierTurn  bool
	SkipRunningID       string
	SkipRunningRevision string
}

type TranscriptUpdate struct {
	TranscriptState
	Versions           []TurnVersion
	ChangedTurns       []Run
	LastOptions        *Options
	NextBeforeSequence int
	RunningRevision    string
	EarlierTurn        *TurnVersion // Outside Versions. ChangedTurns carries its body when needed.
}

func (u *TranscriptUpdate) HasRunningTurn(id string) bool {
	if id == "" {
		return false
	}
	if u.EarlierTurn != nil && u.EarlierTurn.ID == id && u.EarlierTurn.Status == Running {
		return true
	}
	for _, version := range u.Versions {
		if version.ID == id && version.Status == Running {
			return true
		}
	}
	return false
}

type Attachment struct {
	MediaType string
	Data      []byte
}

// TranscriptStream reads forward from one durable snapshot. Next is valid
// for the duration of the repository callback and returns nil at the end.
type TranscriptStream struct {
	RunningRevision string
	Session         *Session
	HeadID          string
	LastOptions     *Options
	TurnCount       int
	Next            func() ([]Run, error)
}

func (t Transcript) LastOptions() *Options {
	if len(t.Turns) == 0 {
		return nil
	}
	options := t.Turns[len(t.Turns)-1].Payload.Options
	return &options
}

type RevertedTurn struct {
	Session Session
	Prompt  string
	Images  []Image
}

type Run struct {
	ID               string
	OwnerID          string
	SessionID        string
	ProjectID        string `json:"-"` // Session's project at admission or claim.
	RetryOf          string // The previous failed attempt, if this turn retries it.
	Sequence         int
	Policy           sandbox.Policy
	Backend          string
	Prompt           string
	Payload          Payload
	Steering         []SteeringMessage
	Parts            []TurnPart
	AgentMessages    []byte `json:"-"`
	CompactedContext []byte `json:"-"`
	ContextTokens    int
	ContextWindow    int
	TokenUsage       *TokenUsage
	LiveContext      ContextUsage
	Status           Status
	Output           string
	CreatedAt        time.Time
	StartedAt        *time.Time
	UpdatedAt        time.Time
	RevertedAt       *time.Time
	StepIndex        int             `json:"-"`
	Checkpoint       *StepCheckpoint `json:"-"`
	LeaseOwner       string          `json:"-"`
	LeaseExpiresAt   *time.Time      `json:"-"`
	StopRequestedAt  *time.Time      `json:"-"`
	LiveRevision     int64           `json:"-"`
}

type Completion struct {
	Result
	Steering      []SteeringMessage
	Status        Status
	UpdatedAt     time.Time
	AwaitSteering bool // Reject a final answer if steering arrived during completion.
	Unstarted     bool // The claim was stopped before it began.
}

type Exchange struct {
	Images           []Image
	Prompt           string
	System           *SystemMessage
	Output           string
	Steering         []SteeringMessage
	AgentMessages    []byte
	CompactedContext []byte
}

type Input struct {
	RunID          string
	Checkpoint     *StepCheckpoint
	DrainSteering  func(context.Context) ([]string, error)
	SaveCheckpoint func(context.Context, StepCheckpoint) error
	IsYieldCancel  func() bool
	OnProgress     func([]TurnPart, ContextUsage)
	// CheckpointSteering commits delivery and its resulting checkpoint together.
	CheckpointSteering func(context.Context, func([]string) (StepCheckpoint, error)) error

	OwnerID   string
	SessionID string
	Prompt    string
	History   []Exchange
	Payload   Payload
	Steering  *Steering
	// ReportParts replaces the displayed suffix starting at offset. The
	// callback consumes the parts before returning.
	ReportParts func(offset int, parts []TurnPart)
	// FinalizeParts marks the first count parts as immutable for this run.
	FinalizeParts func(count int)
	ReportContext func(ContextUsage)
}

// ContextUsage is a transient reading for the current model request.
type ContextUsage struct {
	Tokens    int32 `json:"tokens"`
	Window    int32 `json:"window"`
	Estimated bool  `json:"estimated"`
}

// TokenUsage totals the provider-reported counts for one turn. Input includes
// cache writes, while Cached counts input served from an existing cache.
type TokenUsage struct {
	Input  int32 `json:"input"`
	Cached int32 `json:"cached"`
	Output int32 `json:"output"`
}

type StepOutcome uint8

const (
	StepDone StepOutcome = iota
	StepContinue
	StepYielded
	StepStopped
	StepFailed
)

type StepResult struct {
	Outcome    StepOutcome
	StepIndex  int
	Checkpoint *StepCheckpoint
	Result     Result
}

type StepAgent interface {
	RunStep(ctx context.Context, input Input, workspace sandbox.Workspace) (StepResult, error)
}

type StepEvent struct {
	RunID string `json:"runId"`
}

type StepDispatcher interface {
	DispatchStep(ctx context.Context, event StepEvent) error
}

type Agent interface {
	Run(ctx context.Context, input Input, workspace sandbox.Workspace) (Result, error)
}

// Target supplies the sandbox and agent used by one backend. Resolving an empty
// name selects the instance default. A queued turn retains the selected name.
type Target struct {
	Name          string
	Label         string
	Provider      sandbox.Provider
	ResolveAgent  func(context.Context, string) (Agent, error)
	ValidateAgent func(context.Context, string) error
	Defaults      ProjectSandboxConfig
}

type ResolveTarget func(ctx context.Context, owner, name string) (Target, error)
type ListProjectTargets func(ctx context.Context, owner string) ([]Target, error)

func (t Target) Policies(owner string) []sandbox.Policy {
	if t.Provider == nil || t.ResolveAgent == nil {
		return nil
	}
	return t.Provider.Policies(owner)
}

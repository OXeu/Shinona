package run

import (
	"context"
	"errors"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

type ServiceStores struct {
	Sessions     SessionRepository
	Transcripts  TranscriptRepository
	Turns        TurnRepository
	Admission    TurnAdmissionRepository
	Projects     ProjectRepository
	Preferences  PreferenceRepository
	Steering     SteeringRepository
	RunControl   RunControlRepository
	Steps        StepStore
	ProjectLocks ProjectLockRepository
	Execution    ExecutionRepository
	Dispatcher   StepDispatcher
}

type TurnAdmission struct {
	ProjectID      string
	Sandbox        *ProjectSandboxConfig
	Policy         sandbox.Policy
	HasPersonalSSH bool
}

type TurnAdmissionRepository interface {
	TurnAdmission(ctx context.Context, ownerID, sessionID string) (TurnAdmission, error)
}

type SessionRepository interface {
	CreateSession(context.Context, Session) error
	SessionListSnapshot(ctx context.Context, ownerID string, projectID *string, limit int) (SessionListSnapshot, error)
	SessionListRevision(ctx context.Context, ownerID string) (int64, error)
	sessionProjectReader
	UpdateSession(ctx context.Context, ownerID, sessionID string, changes SessionChanges) (Session, error)
	ArchiveSession(ctx context.Context, ownerID, sessionID string, now time.Time) error
	MarkSessionRead(ctx context.Context, ownerID, sessionID string, through int, throughID string) error
}

type TranscriptRepository interface {
	TranscriptState(ctx context.Context, ownerID, sessionID string) (*TranscriptState, error)
	TranscriptSyncState(ctx context.Context, ownerID, sessionID string) (*TranscriptState, error)
	TranscriptPage(ctx context.Context, ownerID, sessionID string, beforeSequence int) (*Transcript, error)
	TranscriptUpdate(ctx context.Context, ownerID, sessionID string, query TranscriptUpdateQuery) (*TranscriptUpdate, error)
	StreamTranscript(ctx context.Context, ownerID, sessionID string, write func(TranscriptStream) error) error
	Attachment(ctx context.Context, ownerID, sessionID, turnID string, index int) (*Attachment, error)
	AttachmentTurnVisible(ctx context.Context, ownerID, sessionID, turnID string) (bool, error)
}

type TurnRepository interface {
	queuedTurnStopper
	FindTurn(ctx context.Context, ownerID, sessionID, id string) (Run, error)
	RunningTurnSystem(ctx context.Context, ownerID, sessionID string) (*SystemMessage, error)
	// Enqueue checks ownership, project membership, and the per-session queue bound atomically.
	Enqueue(ctx context.Context, item Run, firstTitle string, queue bool) (Run, error)
	// EnqueueRetry also verifies that the retry target is still the latest failed turn.
	EnqueueRetry(ctx context.Context, item Run, options RetryOptions) (Run, error)
	TakeQueued(ctx context.Context, ownerID, sessionID, id string, textOnly bool, now time.Time) (PendingDraft, error)
	RevertTurn(ctx context.Context, ownerID, sessionID, turnID, expectedHeadID string, now time.Time) (RevertedTurn, error)
}

type ProjectRepository interface {
	ProjectSandboxRepository
	CreateProject(context.Context, Project) error
	Projects(ctx context.Context, ownerID string) ([]Project, error)
	Project(ctx context.Context, ownerID, id string) (Project, error)
	RenameProject(ctx context.Context, ownerID, id, name string) (Project, error)
	RemoveProject(ctx context.Context, ownerID, id string) error
	SaveProjectSandboxConfig(ctx context.Context, ownerID, projectID string, config ProjectSandboxConfig) error
	WorkspaceSelection(ctx context.Context, ownerID, sessionID string) (WorkspaceSelection, error)
	SetWorkspaceRoot(ctx context.Context, ownerID, sessionID, projectID, root string) error
}

type PreferenceRepository interface {
	ComposerDefaults(ctx context.Context, ownerID string) (*ComposerDefaults, error)
	SaveComposerDefaults(ctx context.Context, ownerID string, defaults ComposerDefaults) error
	Policy(ctx context.Context, ownerID string) (sandbox.Policy, error)
	SetPolicy(ctx context.Context, ownerID string, choice sandbox.Policy) error
}

type WorkerRepository interface {
	turnClaimer
	ExecutionRepository
	Complete(ctx context.Context, id string, completion Completion) error
}

type ExecutionRepository interface {
	sessionProjectReader
	LoadTurnImages(ctx context.Context, turn Run) ([]Image, error)
	History(ctx context.Context, turn Run, limit int) ([]Exchange, error)
}

type ProjectSandboxRepository interface {
	ProjectSandboxConfig(ctx context.Context, ownerID, projectID string) (*ProjectSandboxConfig, error)
	// RememberProjectSandboxProvider returns the existing or newly saved binding.
	RememberProjectSandboxProvider(ctx context.Context, ownerID, projectID, provider string) (ProjectSandboxConfig, error)
}

type sessionProjectReader interface {
	SessionProject(ctx context.Context, ownerID, sessionID string) (string, error)
}

type turnClaimer interface {
	// ClaimNext claims a queued session head without a step lease. It skips
	// archived sessions, reverted turns, and projects with an unexpired
	// exclusive sandbox lock. Other sessions in the same project can run
	// concurrently. StepStore.ClaimStep with a lease and ListEligibleRuns
	// also consider resumable running heads under the same ordering and lock rules.
	// The claimed turn includes the project's ID from the claim transaction.
	// Stored image contents are loaded separately once execution starts.
	ClaimNext(ctx context.Context, now time.Time) (*Run, error)
}

// ErrTurnClaimed signals that a queued stop raced with the scheduler.
var ErrTurnClaimed = errors.New("the turn has already been claimed")

type queuedTurnStopper interface {
	// StopQueued atomically stops a queued turn and distinguishes a running turn.
	StopQueued(ctx context.Context, ownerID, sessionID, id string, now time.Time) error
}

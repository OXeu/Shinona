// Package sandbox defines the operations an agent can perform in its workspace.
package sandbox

import (
	"context"
	"errors"
	"time"
)

type Policy string

const (
	Fresh  Policy = "FRESH"
	Shared Policy = "SHARED"
)

const (
	ProviderE2B = "e2b"
	ProviderSSH = "ssh"
)

const DefaultCleanupTimeout = 5 * time.Second

var (
	ErrPolicy           = errors.New("that sandbox policy is unavailable for this account")
	ErrWorkspaceMissing = errors.New("this project has no retained workspace")
	ErrProjectChanged   = errors.New("the project sandbox changed, review its current status and try again")
)

// Spec contains provider-independent information about a requested lease.
type Spec struct {
	RunID     string
	OwnerID   string
	SessionID string
	ProjectID string
	Policy    Policy
	Template  string
}

type ProjectKey struct {
	OwnerID   string
	ProjectID string
}

func (s Spec) ProjectKey() ProjectKey {
	return ProjectKey{OwnerID: s.OwnerID, ProjectID: s.ProjectID}
}

// Provider acquires a workspace for a run. It owns cleanup if acquisition fails.
type Provider interface {
	// Policies returns the supported choices for this owner in default order.
	Policies(ownerID string) []Policy
	Acquire(ctx context.Context, spec Spec) (Workspace, error)
}

// IdleTimeout contains project overrides for a provider's idle lease policy.
// A zero duration or empty action inherits that field's provider default.
type IdleTimeout struct {
	After  time.Duration
	Action string
}

// IdleTimeoutProvider returns a project view of the provider with overridden
// timeouts. Existing provider instances keep their configuration.
type IdleTimeoutProvider interface {
	WithIdleTimeout(IdleTimeout) ManagedProjectProvider
}

// ProjectProvider shares a workspace across an owner's sessions in a project.
// An empty ProjectID selects the owner's default project. OpenProject must
// return ErrWorkspaceMissing when no workspace has been provisioned.
type ProjectProvider interface {
	Provider
	OpenProject(ctx context.Context, spec Spec) (Workspace, error)
}

// ProjectInspector runs a read-only operation on a retained project. It may
// retry the operation after a transport failure and owns the workspace lease.
type ProjectInspector interface {
	InspectProject(ctx context.Context, spec Spec, inspect func(context.Context, Workspace) error) error
}

type ProjectState string

const (
	ProjectNone        ProjectState = "NONE"
	ProjectRunning     ProjectState = "RUNNING"
	ProjectPaused      ProjectState = "PAUSED"
	ProjectStopped     ProjectState = "STOPPED"
	ProjectMissing     ProjectState = "MISSING"
	ProjectUnavailable ProjectState = "UNAVAILABLE"
)

type ProjectStatus struct {
	ID        string
	State     ProjectState
	OnTimeout string
}

type ManagedProjectProvider interface {
	ProjectProvider
	ProjectStatus(context.Context, Spec) (ProjectStatus, error)
	// A nil expectedID selects the current sandbox. A non-nil ID must match
	// under the provisioning lock. An empty ID expects no sandbox.
	DestroyProject(ctx context.Context, spec Spec, expectedID *string) error
}

const (
	TimeoutPause      = "pause"
	TimeoutKill       = "kill"
	MaxTimeoutSeconds = 86400
)

// Workspace owns the lease until Close. Paths are relative to its working
// directory. A workspace directory is a convenience, not an isolation boundary.
// Inspection commands can run concurrently with the agent's operations.
// Close releases the provider's resources and must accept a fresh context.
type Workspace interface {
	ReadFile(ctx context.Context, path string) ([]byte, error)
	WriteFile(ctx context.Context, path string, data []byte) error
	Exec(ctx context.Context, command Command) (Result, error)
	Close(ctx context.Context) error
}

var ErrDurableDetached = errors.New("durable command detached before completion")

type DurableExecOptions struct {
	// OnUpdate receives capped snapshots of output while the command runs.
	OnUpdate func(stdout, stderr string)
	// KillOnCancel can return false to leave the command running for reattachment.
	// A nil function stops the command on cancellation.
	KillOnCancel func(ctx context.Context) bool
}

// DurableExecWorkspace can reattach to a command by key within the same sandbox.
type DurableExecWorkspace interface {
	ExecDurable(ctx context.Context, key string, command Command, opts DurableExecOptions) (Result, error)
}

// Command invokes a program inside the workspace. Shell use is explicit.
type Command struct {
	Program string
	Args    []string
	// StdoutLimit overrides the default capture size up to MaxFileBytes.
	StdoutLimit int
}

func (c Command) OutputLimit() int {
	if c.StdoutLimit <= 0 {
		return DefaultOutputLimit
	}
	return min(c.StdoutLimit, MaxFileBytes)
}

// Shell uses Bash when the template provides it, with a POSIX shell fallback.
func Shell(args ...string) Command {
	const preferBash = `if command -v bash >/dev/null 2>&1; then exec bash "$@"; fi; exec sh "$@"`
	return Command{Program: "sh", Args: append([]string{"-c", preferBash, "sh"}, args...)}
}

// Result contains process output. A successful Exec includes the exit code,
// even for a nonzero exit. On error, Exec may return output captured so far.
type Result struct {
	ExitCode    int
	ExitDetail  string
	Stdout      string
	Stderr      string
	Truncated   bool
	StdoutPath  string
	StderrPath  string
	StdoutBytes int64
	StderrBytes int64
}

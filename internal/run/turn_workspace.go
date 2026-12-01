package run

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"

	"github.com/OXeu/shinona/internal/sandbox"
)

var (
	errWorkspaceSetup        = errors.New("could not prepare the sandbox")
	errClaimedProjectChanged = errors.New("the conversation moved after this turn was claimed")
)

type turnWorkspace struct {
	repo     ExecutionRepository
	projects ProjectSandboxRepository
	resolve  ResolveTarget
	controls *Controls
	limits   WorkspaceTimeouts
	logger   *slog.Logger
}

func (w turnWorkspace) run(ctx, cleanup context.Context, active *activeTurn,
	execute func(Agent, sandbox.Workspace, Run, []Exchange, bool) (Result, error),
) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	startup, cancelStartup := context.WithTimeout(ctx, w.limits.Lifecycle)
	defer cancelStartup()
	item := active.item
	spec := sandbox.Spec{OwnerID: item.OwnerID, SessionID: item.SessionID, ProjectID: item.ProjectID, Policy: sandbox.Shared}
	release, err := w.lockTurnProject(startup, item, spec.ProjectKey())
	if err != nil {
		return Result{}, err
	}
	defer release()
	spec, target, err := projectTarget(startup, w.projects, w.resolve, spec, item.Backend, true)
	if err != nil {
		return Result{}, fmt.Errorf("load workspace project: %w", err)
	}
	spec.RunID = item.ID
	var projectID *string
	_, project := target.Provider.(sandbox.ProjectProvider)
	if project {
		projectID = &spec.ProjectID
	} else {
		spec.Policy = item.Policy
	}
	if !slices.Contains(target.Policies(item.OwnerID), spec.Policy) {
		return Result{}, ErrPolicy
	}
	agent, err := target.ResolveAgent(startup, item.OwnerID)
	if err != nil {
		return Result{}, err
	}
	if len(item.Payload.Images) != 0 {
		item.Payload.Images, err = w.repo.LoadTurnImages(startup, item)
		if err != nil {
			return Result{}, fmt.Errorf("load turn attachments: %w", err)
		}
	}
	history, err := w.repo.History(startup, item, 0)
	if err != nil {
		return Result{}, fmt.Errorf("load conversation: %w", err)
	}
	if err := startup.Err(); err != nil {
		return Result{}, err
	}
	// Providers can use Acquire's context to maintain the lease after startup.
	lease, cancelLease := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelLease()
	stopStartup := context.AfterFunc(startup, cancelLease)
	defer stopStartup()
	workspace, err := target.Provider.Acquire(lease, spec)
	stopStartup()
	startupErr := startup.Err()
	cancelStartup()
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", errWorkspaceSetup, errors.Join(err, startupErr))
	}
	defer w.closeTurnWorkspace(cleanup, item.ID, workspace)
	if startupErr != nil {
		w.controls.beginCompletion(active)
		return Result{}, startupErr
	}
	detach := w.controls.publishWorkspace(active, workspace, projectID)
	defer detach()
	// Freeze the outcome before draining borrowed readers or closing the
	// workspace. Neither cleanup step should accept a late stop request.
	defer w.controls.beginCompletion(active)
	return execute(agent, workspace, item, history, project || spec.Policy != sandbox.Fresh)
}

func (w turnWorkspace) lockTurnProject(ctx context.Context, item Run, key sandbox.ProjectKey) (func(), error) {
	// Sessions take the project gate as a shared holder so that sessions of one
	// project run at the same time. Changing the project sandbox still takes it
	// exclusively.
	release, err := w.controls.leases.Acquire(ctx, key, true)
	if err != nil {
		return nil, fmt.Errorf("lock workspace project: %w", err)
	}
	project, err := w.repo.SessionProject(ctx, item.OwnerID, item.SessionID)
	if err != nil {
		release()
		return nil, fmt.Errorf("load session project: %w", err)
	}
	if project != item.ProjectID {
		release()
		return nil, errClaimedProjectChanged
	}
	return release, nil
}
func (w turnWorkspace) closeTurnWorkspace(ctx context.Context, id string, workspace sandbox.Workspace) {
	defer func() {
		if recover() != nil {
			w.logger.Error("panic closing turn workspace", "run_id", id, "stack", string(debug.Stack()))
		}
	}()
	_ = w.limits.closeResource(ctx, w.logger, workspace.Close)
}

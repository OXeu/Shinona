package rest

import (
	"context"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/workspace"
)

type workspaceResultParser func(context.Context, sandbox.Result) (any, error)

type workspaceInspection struct {
	command sandbox.Command
	parse   workspaceResultParser
}

type durableWorkspacePeek struct {
	key, sessionID string
	stdoutLimit    int
	parse          workspaceResultParser
}

func workspaceRoute[Input interface{ sessionID() string }](
	r *handler, body bool, prepare func(context.Context, Input) (peekWork, error),
) gin.HandlerFunc {
	return peekRoute(r, body, func(ctx context.Context, args Input) (peekWork, error) {
		if _, err := r.service.WorkspaceSelection(ctx, auth.CurrentUser(ctx).ID, args.sessionID()); err != nil {
			return nil, r.workspaceError(err)
		}
		return prepare(ctx, args)
	})
}

func inspection[Output any](command sandbox.Command, parse func(sandbox.Result) (Output, error)) workspaceInspection {
	return workspaceInspection{command: command, parse: func(_ context.Context, result sandbox.Result) (any, error) {
		return parse(result)
	}}
}

// Read the selection inside the workspace lease. Project removal can move a
// session to the default workspace while it opens.
func (r *handler) inspectRepository(
	id string, build func(workspace.Repository, run.WorkspaceSelection) (workspaceInspection, error),
) peekWork {
	return r.inspectWorkspace(id, func(ctx context.Context) (workspaceInspection, error) {
		selection, err := r.service.WorkspaceSelection(ctx, auth.CurrentUser(ctx).ID, id)
		if err != nil {
			return workspaceInspection{}, err
		}
		return build(workspace.New(nil).At(selection.Root), selection)
	})
}

func (r *handler) inspectWorkspace(id string, build func(context.Context) (workspaceInspection, error)) peekWork {
	return func(ctx context.Context, key string) (peekResult, *durableWorkspacePeek) {
		var body any
		var job *durableWorkspacePeek
		err := r.service.InspectWorkspace(ctx, auth.CurrentUser(ctx).ID, id, func(ctx context.Context, ws sandbox.Workspace) error {
			inspect, err := build(ctx)
			if err != nil {
				return err
			}
			snapshot, err := sandbox.StartDurableCommand(ctx, ws, key, inspect.command)
			if err != nil {
				return err
			}
			if snapshot.State == sandbox.DurableRunning {
				job = &durableWorkspacePeek{key: key, sessionID: id, stdoutLimit: inspect.command.StdoutLimit, parse: inspect.parse}
				return nil
			}
			body, err = parseWorkspaceSnapshot(ctx, snapshot, inspect.parse)
			return err
		})
		if err != nil {
			return peekResult{err: r.workspaceError(err)}, nil
		}
		return peekResult{status: http.StatusOK, body: body}, job
	}
}

func (r *handler) peekWorkspaceJob(c *gin.Context, id string, found sandboxPeekLookup) {
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()
	stop := context.AfterFunc(r.sandboxPeeks.lifetime, cancel)
	defer stop()
	// Release the reservation even if the request recovery catches a panic.
	released := false
	defer func() {
		if !released {
			r.sandboxPeeks.finishProbe(id, found.entry, false)
		}
	}()
	result, done := r.probeWorkspace(ctx, found.job)
	present := r.sandboxPeeks.finishProbe(id, found.entry, done)
	released = true
	switch {
	case !present:
		writeError(c, errPeekNotFound)
	case done:
		result.deliver(c)
	default:
		writePeekPending(c, id)
	}
}

func (r *handler) probeWorkspace(ctx context.Context, job *durableWorkspacePeek) (peekResult, bool) {
	var body any
	var running bool
	err := r.service.InspectWorkspace(ctx, auth.CurrentUser(ctx).ID, job.sessionID, func(ctx context.Context, ws sandbox.Workspace) error {
		snapshot, err := sandbox.ProbeDurableCommand(ctx, ws, job.key, job.stdoutLimit)
		if err != nil {
			return err
		}
		running = snapshot.State == sandbox.DurableRunning
		if running {
			return nil
		}
		body, err = parseWorkspaceSnapshot(ctx, snapshot, job.parse)
		return err
	})
	return peekResult{status: http.StatusOK, body: body, err: r.workspaceError(err)}, err != nil || !running
}

func parseWorkspaceSnapshot(ctx context.Context, snapshot sandbox.DurableSnapshot, parse workspaceResultParser) (any, error) {
	if snapshot.State != sandbox.DurableDone {
		return nil, fmt.Errorf("durable workspace command returned state %q", snapshot.State)
	}
	return parse(ctx, snapshot.Result)
}

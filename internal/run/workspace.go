package run

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/timing"
)

var (
	ErrWorkspaceUnavailable = errors.New("this session has no retained workspace")
	ErrWorkspaceBusy        = errors.New("the workspace is busy")
)

const completionWriteTimeout = 10 * time.Second

type WorkspaceTimeouts struct {
	Operation time.Duration
	Lifecycle time.Duration
	Cleanup   time.Duration
}

func DefaultWorkspaceTimeouts() WorkspaceTimeouts {
	return WorkspaceTimeouts{Operation: 15 * time.Second, Lifecycle: 2 * time.Minute, Cleanup: sandbox.DefaultCleanupTimeout}
}

// WorkerShutdownTimeout bounds the worker's workspace cleanup and completion writes.
func (limits WorkspaceTimeouts) WorkerShutdownTimeout() time.Duration {
	return limits.Cleanup + completionWriteTimeout
}

type liveWorkspace struct {
	workspace sandbox.Workspace
	ctx       context.Context
	readers   sync.WaitGroup
}

func (c *Controls) publishWorkspace(active *activeTurn, ws sandbox.Workspace, projectID *string) func() {
	ctx, cancel := context.WithCancel(active.ctx)
	lease := &liveWorkspace{workspace: ws, ctx: ctx}
	key := sandbox.ProjectKey{OwnerID: active.item.OwnerID}
	c.mu.Lock()
	active.workspace = lease
	if projectID != nil {
		key.ProjectID = *projectID
		if c.liveProjects == nil {
			c.liveProjects = make(map[sandbox.ProjectKey][]*liveWorkspace)
		}
		c.liveProjects[key] = append(c.liveProjects[key], lease)
	}
	c.mu.Unlock()

	return func() {
		c.mu.Lock()
		active.workspace = nil
		if projectID != nil {
			c.removeLiveLocked(key, lease)
		}
		c.mu.Unlock()
		cancel()
		// Drain borrowed readers before the worker closes the provider's lease.
		lease.readers.Wait()
	}
}

// removeLiveLocked drops one lease. Sessions of one project each publish
// their own lease under the same key.
func (c *Controls) removeLiveLocked(key sandbox.ProjectKey, lease *liveWorkspace) {
	remaining := slices.DeleteFunc(c.liveProjects[key], func(entry *liveWorkspace) bool { return entry == lease })
	if len(remaining) == 0 {
		delete(c.liveProjects, key)
		return
	}
	c.liveProjects[key] = remaining
}

func (s *Service) borrowWorkspace(ctx context.Context, owner, id string) (*liveWorkspace, error) {
	c := s.controls
	c.mu.Lock()
	active := c.active[sessionKey{owner, id}]
	if active != nil && active.workspace != nil && active.workspace.ctx.Err() == nil {
		live := active.workspace
		live.readers.Add(1)
		c.mu.Unlock()
		return live, nil
	}
	shared := len(c.liveProjects) != 0
	c.mu.Unlock()
	if !shared {
		return nil, nil
	}
	projectID, err := s.stores.Sessions.SessionProject(ctx, owner, id)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	// Sessions of one project publish several leases. Borrow any lease that
	// is still active.
	for _, candidate := range c.liveProjects[sandbox.ProjectKey{OwnerID: owner, ProjectID: projectID}] {
		if candidate.ctx.Err() != nil {
			continue
		}
		candidate.readers.Add(1)
		return candidate, nil
	}
	return nil, nil
}

// InspectWorkspace can borrow a live lease for the same project. Between
// turns, several readers may open the retained workspace concurrently.
func (s *Service) InspectWorkspace(ctx context.Context, owner, id string, inspect func(context.Context, sandbox.Workspace) error) error {
	ctx, cancel := context.WithTimeout(ctx, s.workspace.Operation)
	defer cancel()
	live, err := s.borrowWorkspace(ctx, owner, id)
	if err != nil {
		return err
	}
	if live == nil {
		return s.withWorkspace(ctx, owner, id, true, inspect)
	}
	defer live.readers.Done()
	stop := context.AfterFunc(live.ctx, cancel)
	defer stop()
	err = inspect(ctx, live.workspace)
	if errors.Is(err, context.Canceled) && live.ctx.Err() != nil {
		return ErrWorkspaceBusy
	}
	return err
}

// WithWorkspace shares the lease gate with agent execution. It reopens the
// retained workspace for an account's session or project.
func (s *Service) WithWorkspace(ctx context.Context, owner, id string, use func(context.Context, sandbox.Workspace) error) error {
	ctx, cancel := context.WithTimeout(ctx, s.workspace.Operation)
	defer cancel()
	return s.withWorkspace(ctx, owner, id, false, use)
}

// A project deletion can move a session to the default project while a
// request waits for its gate. Verify membership after acquiring the gate.
func lockSessionProject(ctx context.Context, repo sessionProjectReader, owner, id string,
	acquire func(sandbox.ProjectKey) (func(), error),
) (sandbox.Spec, func(), error) {
	for {
		project, err := repo.SessionProject(ctx, owner, id)
		if err != nil {
			return sandbox.Spec{}, nil, err
		}
		spec := sandbox.Spec{OwnerID: owner, SessionID: id, ProjectID: project, Policy: sandbox.Shared}
		release, err := acquire(spec.ProjectKey())
		if err != nil {
			return sandbox.Spec{}, nil, err
		}
		current, err := repo.SessionProject(ctx, owner, id)
		if err == nil && current == project {
			return spec, release, nil
		}
		release()
		if err != nil {
			return sandbox.Spec{}, nil, err
		}
	}
}

func (s *Service) withWorkspace(ctx context.Context, owner, id string, readOnly bool,
	use func(context.Context, sandbox.Workspace) error,
) (err error) {
	acquired := sync.OnceFunc(timing.Start(ctx, "workspace_acquire"))
	defer acquired()
	resolve := sync.OnceFunc(timing.Start(ctx, "workspace_resolve"))
	defer resolve()
	spec, release, err := lockSessionProject(ctx, s.stores.Sessions, owner, id, func(key sandbox.ProjectKey) (func(), error) {
		if release, ok := s.controls.leases.TryAcquire(key, readOnly); ok {
			return release, nil
		}
		return nil, ErrWorkspaceBusy
	})
	if err != nil {
		return err
	}
	defer release()
	spec, target, err := s.resolveExistingWorkspace(ctx, spec)
	resolve()
	if err != nil {
		return err
	}
	if inspector, ok := target.Provider.(sandbox.ProjectInspector); readOnly && ok {
		return workspaceAvailability(inspector.InspectProject(ctx, spec, func(ctx context.Context, ws sandbox.Workspace) error {
			acquired()
			return use(ctx, ws)
		}))
	}
	ws, err := openProjectWorkspace(ctx, spec, target, ErrWorkspaceUnavailable)
	acquired()
	if err != nil {
		return workspaceAvailability(err)
	}
	defer func() {
		release := timing.Start(ctx, "workspace_release")
		closeErr := s.workspace.closeResource(context.WithoutCancel(ctx), s.log(), ws.Close)
		release()
		// Keep an acknowledged operation successful even if lease cleanup fails.
		if err != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	return use(ctx, ws)
}

func (limits WorkspaceTimeouts) closeResource(ctx context.Context, logger *slog.Logger, close func(context.Context) error) error {
	cleanup, cancel := context.WithTimeout(ctx, limits.Cleanup)
	defer cancel()
	err := close(cleanup)
	if err != nil {
		logger.Warn("close workspace resource", "error", err)
	}
	return err
}

func workspaceAvailability(err error) error {
	if errors.Is(err, sandbox.ErrWorkspaceMissing) {
		return ErrWorkspaceUnavailable
	}
	return err
}

func (s *Service) resolveExistingWorkspace(ctx context.Context, spec sandbox.Spec) (sandbox.Spec, Target, error) {
	spec, target, err := projectTarget(ctx, s.stores.Projects, s.resolve, spec, "", false)
	if err != nil {
		return spec, target, err
	}
	spec.RunID = s.newID()
	return spec, target, nil
}

func openProjectWorkspace(ctx context.Context, spec sandbox.Spec, target Target, unavailable error) (sandbox.Workspace, error) {
	if project, ok := target.Provider.(sandbox.ProjectProvider); ok {
		return project.OpenProject(ctx, spec)
	}
	return nil, unavailable
}

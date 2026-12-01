package rest

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/workspace"
)

type workspaceArgs struct {
	SessionID string `uri:"id" json:"-"`
}

func (args workspaceArgs) sessionID() string { return args.SessionID }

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

type workspaceSelection struct {
	ProjectID string `json:"projectId"`
	Root      string `json:"root"`
}

type workspaceChangesResponse struct {
	workspace.Changes
	Selection workspaceSelection `json:"selection"`
}

func (r *handler) WorkspaceRoot(ctx context.Context, args workspaceArgs) (string, error) {
	selection, err := r.service.WorkspaceSelection(ctx, auth.CurrentUser(ctx).ID, args.SessionID)
	return selection.Root, r.apiError(err)
}

func (r *handler) SetWorkspaceRoot(_ context.Context, args struct {
	workspaceArgs
	Root string
}) (peekWork, error) {
	reset := args.Root == "" || args.Root == "."
	if !reset && !validWorkspacePath(args.Root) {
		return nil, errWorkspaceRoot
	}
	return peekOutput(http.StatusOK, func(ctx context.Context) (string, error) {
		owner := auth.CurrentUser(ctx).ID
		if reset {
			root, err := r.service.SetWorkspaceRoot(ctx, owner, args.SessionID, args.Root, nil)
			return root, r.workspaceError(err)
		}
		root, err := r.resolveWorkspaceRoot(ctx, owner, args.SessionID, args.Root)
		return root, r.workspaceError(err)
	}), nil
}

func (r *handler) resolveWorkspaceRoot(ctx context.Context, owner, id, root string) (string, error) {
	var projectID string
	err := r.service.InspectWorkspace(ctx, owner, id, func(ctx context.Context, ws sandbox.Workspace) error {
		selection, err := r.service.WorkspaceSelection(ctx, owner, id)
		if err != nil {
			return err
		}
		projectID = selection.ProjectID
		return workspace.New(ws).ResolveRoot(ctx, root)
	})
	if errors.Is(err, workspace.ErrPath) {
		return "", errWorkspaceRoot
	}
	if err != nil {
		return "", err
	}
	return r.service.SetWorkspaceRoot(ctx, owner, id, root, func(ctx context.Context, _ string) error {
		// Keep the write on the project whose directory was validated.
		selection, err := r.service.WorkspaceSelection(ctx, owner, id)
		if err != nil {
			return err
		}
		if selection.ProjectID != projectID {
			return run.ErrWorkspaceBusy
		}
		return nil
	})
}

func inspectWorkspace[Output any](
	r *handler, id string, inspect func(context.Context, workspace.Repository) (Output, error),
) peekWork {
	return peekOutput(http.StatusOK, func(ctx context.Context) (Output, error) {
		var body Output
		err := r.service.InspectWorkspace(ctx, auth.CurrentUser(ctx).ID, id, func(ctx context.Context, ws sandbox.Workspace) error {
			var err error
			body, err = inspect(ctx, workspace.New(ws))
			return err
		})
		return body, r.workspaceError(err)
	})
}

// Read the selection inside the workspace lease. Project removal can move a
// session to the default workspace while it opens.
func inspectSelectedWorkspace[Output any](
	r *handler, id string, inspect func(context.Context, workspace.Repository, run.WorkspaceSelection) (Output, error),
) peekWork {
	return inspectWorkspace(r, id, func(ctx context.Context, repo workspace.Repository) (Output, error) {
		selection, err := r.service.WorkspaceSelection(ctx, auth.CurrentUser(ctx).ID, id)
		if err != nil {
			var empty Output
			return empty, err
		}
		return inspect(ctx, repo.At(selection.Root), selection)
	})
}

func (r *handler) WorkspaceChanges(_ context.Context, args workspaceArgs) (peekWork, error) {
	return inspectSelectedWorkspace(r, args.SessionID,
		func(ctx context.Context, repo workspace.Repository, selection run.WorkspaceSelection) (workspaceChangesResponse, error) {
			changes, err := repo.Changes(ctx)
			return workspaceChangesResponse{Changes: changes, Selection: workspaceSelection(selection)}, err
		}), nil
}

func (r *handler) WorkspaceHistory(_ context.Context, args workspaceArgs) (peekWork, error) {
	return inspectSelectedWorkspace(r, args.SessionID,
		func(ctx context.Context, repo workspace.Repository, _ run.WorkspaceSelection) (workspace.History, error) {
			return repo.History(ctx)
		}), nil
}

func (r *handler) WorkspaceDirectory(_ context.Context, args struct {
	workspaceArgs
	Path string `form:"path"`
}) (peekWork, error) {
	if args.Path != "." && !validWorkspacePath(args.Path) {
		return nil, r.workspaceError(workspace.ErrPath)
	}
	return inspectWorkspace(r, args.SessionID, func(ctx context.Context, repo workspace.Repository) (workspace.Directory, error) {
		return repo.Directory(ctx, args.Path)
	}), nil
}

func (r *handler) WorkspacePreview(_ context.Context, args struct {
	workspaceArgs
	Path     string  `form:"path"`
	Diff     bool    `form:"diff"`
	Revision *string `form:"revision"`
}) (peekWork, error) {
	if args.Diff {
		return r.workspaceDiff(args.SessionID, args.Path, args.Revision)
	}
	if !validWorkspacePath(args.Path) {
		return nil, r.workspaceError(workspace.ErrPath)
	}
	return inspectWorkspace(r, args.SessionID, func(ctx context.Context, repo workspace.Repository) (workspace.Preview, error) {
		return repo.File(ctx, args.Path)
	}), nil
}

func (r *handler) workspaceDiff(id, path string, requestedRevision *string) (peekWork, error) {
	revision := stringValue(requestedRevision)
	if revision == "" && !validWorkspacePath(path) || revision != "" && !validWorkspaceRevision(revision) {
		return nil, r.workspaceError(workspace.ErrPath)
	}
	return inspectSelectedWorkspace(r, id,
		func(ctx context.Context, repo workspace.Repository, _ run.WorkspaceSelection) (workspace.Preview, error) {
			return repo.Diff(ctx, path, revision)
		}), nil
}

// Reject malformed paths and revisions before opening a workspace. Repository
// operations enforce the same syntax when they execute.
func validWorkspacePath(path string) bool {
	return path != "." && len(path) <= 1024 && fs.ValidPath(path) && !strings.ContainsRune(path, 0) &&
		!slices.Contains(strings.Split(path, "/"), ".git")
}

func validWorkspaceRevision(revision string) bool {
	return (len(revision) == 40 || len(revision) == 64) && strings.Trim(revision, "0123456789abcdef") == ""
}

func (r *handler) CommitWorkspace(_ context.Context, args struct {
	workspaceArgs
	Message   string
	Paths     []string
	Selection *workspaceSelection
}) (peekWork, error) {
	if args.Selection == nil {
		return nil, errWorkspaceSelection
	}
	return peekOutput(http.StatusCreated, func(ctx context.Context) (string, error) {
		user := auth.CurrentUser(ctx)
		var hash string
		err := r.service.WithWorkspace(ctx, user.ID, args.SessionID, func(ctx context.Context, ws sandbox.Workspace) error {
			selection, err := r.service.WorkspaceSelection(ctx, user.ID, args.SessionID)
			if err != nil {
				return err
			}
			if selection != run.WorkspaceSelection(*args.Selection) {
				return errWorkspaceSelection
			}
			hash, err = workspace.New(ws).At(selection.Root).Commit(ctx, user.Email, args.Message, args.Paths)
			return err
		})
		return hash, r.workspaceError(err)
	}), nil
}

package rest

import (
	"context"
	"errors"
	"net/http"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/workspace"
)

type workspaceArgs struct {
	SessionID string `uri:"id" json:"-"`
}

func (args workspaceArgs) sessionID() string { return args.SessionID }

type workspaceSelection struct {
	ProjectID string `json:"projectId"`
	Root      string `json:"root"`
}

type workspaceChangesResponse struct {
	workspace.Changes
	Selection workspaceSelection `json:"selection"`
}

var errWorkspaceSelection = codedError{
	errors.New("the workspace selection changed, review the current changes"), "WORKSPACE_SELECTION_CHANGED",
}

func (r *handler) WorkspaceRoot(ctx context.Context, args workspaceArgs) (string, error) {
	selection, err := r.service.WorkspaceSelection(ctx, auth.CurrentUser(ctx).ID, args.SessionID)
	return selection.Root, r.apiError(err)
}

func (r *handler) SetWorkspaceRoot(_ context.Context, args struct {
	workspaceArgs
	Root string
}) (peekWork, error) {
	repo := workspace.New(nil)
	command, noop, err := repo.ResolveRootCommand(args.Root)
	if err != nil {
		return nil, r.workspaceError(errWorkspaceRoot)
	}
	if noop {
		return peekOutput(http.StatusOK, func(ctx context.Context) (string, error) {
			root, err := r.service.SetWorkspaceRoot(ctx, auth.CurrentUser(ctx).ID, args.SessionID, args.Root, nil)
			return root, r.workspaceError(err)
		}), nil
	}
	return r.inspectRepository(args.SessionID, func(_ workspace.Repository, selection run.WorkspaceSelection) (workspaceInspection, error) {
		parse := func(ctx context.Context, result sandbox.Result) (any, error) {
			if err := repo.ParseResolveRoot(result); err != nil {
				return nil, errWorkspaceRoot
			}
			owner := auth.CurrentUser(ctx).ID
			return r.service.SetWorkspaceRoot(ctx, owner, args.SessionID, args.Root, func(ctx context.Context, _ string) error {
				// Keep the write on the project whose directory was validated.
				current, err := r.service.WorkspaceSelection(ctx, owner, args.SessionID)
				if err != nil {
					return err
				}
				if current.ProjectID != selection.ProjectID {
					return run.ErrWorkspaceBusy
				}
				return nil
			})
		}
		return workspaceInspection{command: command, parse: parse}, nil
	}), nil
}

func (r *handler) WorkspaceChanges(_ context.Context, args workspaceArgs) (peekWork, error) {
	return r.inspectRepository(args.SessionID, func(repo workspace.Repository, selection run.WorkspaceSelection) (workspaceInspection, error) {
		return inspection(repo.ChangesCommand(), func(result sandbox.Result) (workspaceChangesResponse, error) {
			changes, err := repo.ParseChanges(result)
			return workspaceChangesResponse{Changes: changes, Selection: workspaceSelection(selection)}, err
		}), nil
	}), nil
}

func (r *handler) WorkspaceHistory(_ context.Context, args workspaceArgs) (peekWork, error) {
	return r.inspectRepository(args.SessionID, func(repo workspace.Repository, _ run.WorkspaceSelection) (workspaceInspection, error) {
		return inspection(repo.HistoryCommand(), repo.ParseHistory), nil
	}), nil
}

func (r *handler) WorkspaceDirectory(_ context.Context, args struct {
	workspaceArgs
	Path string `form:"path"`
}) (peekWork, error) {
	repo := workspace.New(nil)
	command, err := repo.DirectoryCommand(args.Path)
	if err != nil {
		return nil, r.workspaceError(err)
	}
	return r.inspectWorkspace(args.SessionID, func(context.Context) (workspaceInspection, error) {
		return inspection(command, func(result sandbox.Result) (workspace.Directory, error) {
			return repo.ParseDirectory(args.Path, result)
		}), nil
	}), nil
}

func (r *handler) WorkspacePreview(_ context.Context, args struct {
	workspaceArgs
	Path     string  `form:"path"`
	Diff     bool    `form:"diff"`
	Revision *string `form:"revision"`
}) (peekWork, error) {
	repo := workspace.New(nil)
	if args.Diff {
		revision := ""
		if args.Revision != nil {
			revision = *args.Revision
		}
		if _, err := repo.DiffCommand(args.Path, revision); err != nil {
			return nil, r.workspaceError(err)
		}
		return r.inspectRepository(args.SessionID, func(repo workspace.Repository, _ run.WorkspaceSelection) (workspaceInspection, error) {
			command, err := repo.DiffCommand(args.Path, revision)
			return inspection(command, repo.ParseDiff), err
		}), nil
	}
	command, err := repo.FileCommand(args.Path)
	if err != nil {
		return nil, r.workspaceError(err)
	}
	return r.inspectWorkspace(args.SessionID, func(context.Context) (workspaceInspection, error) {
		return inspection(command, repo.ParseFile), nil
	}), nil
}

func (r *handler) CommitWorkspace(_ context.Context, args struct {
	SessionID string `uri:"id" json:"-"`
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

var errWorkspaceRoot = codedError{run.ErrWorkspaceRoot, "WORKSPACE_INVALID_ROOT"}

// workspaceError maps a workspace failure to its stable API error code.
func (r *handler) workspaceError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errWorkspaceRoot), errors.Is(err, run.ErrWorkspaceRoot):
		return errWorkspaceRoot
	case errors.Is(err, errWorkspaceSelection):
		return errWorkspaceSelection
	case errors.Is(err, run.ErrWorkspaceUnavailable):
		return codedError{run.ErrWorkspaceUnavailable, "WORKSPACE_UNAVAILABLE"}
	case errors.Is(err, run.ErrWorkspaceBusy):
		return codedError{run.ErrWorkspaceBusy, "WORKSPACE_BUSY"}
	case errors.Is(err, workspace.ErrRepository):
		return codedError{workspace.ErrRepository, "WORKSPACE_NO_REPOSITORY"}
	case errors.Is(err, workspace.ErrPath):
		return codedError{workspace.ErrPath, "WORKSPACE_INVALID_PATH"}
	case errors.Is(err, workspace.ErrBinary):
		return codedError{workspace.ErrBinary, "WORKSPACE_BINARY_FILE"}
	case errors.Is(err, workspace.ErrCommit):
		return codedError{workspace.ErrCommit, "WORKSPACE_COMMIT_FAILED"}
	default:
		return r.apiError(err)
	}
}

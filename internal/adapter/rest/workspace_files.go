package rest

import (
	"bytes"
	"cmp"
	"context"
	"errors"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/workspace"
)

type workspacePathArgs struct {
	workspaceArgs
	Path string `json:"path" form:"path"`
}

type workspacePathResponse struct {
	Path string `json:"path"`
}

func (r *handler) changeWorkspace(ctx context.Context, id string, change func(context.Context, workspace.Repository) error) error {
	err := r.service.WithWorkspace(ctx, auth.CurrentUser(ctx).ID, id, func(ctx context.Context, ws sandbox.Workspace) error {
		return change(ctx, workspace.New(ws))
	})
	return r.workspaceError(err)
}

func (r *handler) writeWorkspaceFile(ctx context.Context, args struct {
	workspacePathArgs
	Content *string `json:"content"`
}) (workspacePathResponse, error) {
	if args.Content == nil {
		return workspacePathResponse{}, codedError{errors.New("file content must be a string"), "INVALID_JSON"}
	}
	err := r.changeWorkspace(ctx, args.SessionID, func(ctx context.Context, repo workspace.Repository) error {
		return repo.WriteTextFile(ctx, args.Path, *args.Content)
	})
	return workspacePathResponse{Path: args.Path}, err
}

func (r *handler) makeWorkspaceDirectory(ctx context.Context, args workspacePathArgs) (workspacePathResponse, error) {
	err := r.changeWorkspace(ctx, args.SessionID, func(ctx context.Context, repo workspace.Repository) error {
		return repo.CreateDirectory(ctx, args.Path)
	})
	return workspacePathResponse{Path: args.Path}, err
}

func (r *handler) deleteWorkspaceFile(ctx context.Context, args workspacePathArgs) error {
	return r.changeWorkspace(ctx, args.SessionID, func(ctx context.Context, repo workspace.Repository) error {
		return repo.DeletePath(ctx, args.Path)
	})
}

func (r *handler) rawWorkspaceFile(c *gin.Context) {
	r.downloadWorkspace(c, c.Query("path"), c.Query("download") != "1", workspace.Repository.ReadRawFile)
}

func (r *handler) archiveWorkspace(c *gin.Context) {
	r.downloadWorkspace(c, cmp.Or(c.Query("path"), "."), false, workspace.Repository.DownloadArchive)
}

func (r *handler) downloadWorkspace(c *gin.Context, path string, inline bool,
	read func(workspace.Repository, context.Context, string, int64) (workspace.RawFile, error),
) {
	ctx := c.Request.Context()
	var file workspace.RawFile
	err := r.service.InspectWorkspace(ctx, auth.CurrentUser(ctx).ID, c.Param("id"), func(ctx context.Context, ws sandbox.Workspace) error {
		var err error
		file, err = read(workspace.New(ws), ctx, path, 0)
		return err
	})
	if err != nil {
		writeError(c, r.workspaceError(err))
		return
	}
	err = writeFileContent(c, file.Name, file.MediaType, file.Size, inline, bytes.NewReader(file.Data))
	r.finishFileContent(c, err)
}

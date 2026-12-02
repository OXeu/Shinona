package rest

import (
	"context"
	"io"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
)

type artifactArgs struct {
	ArtifactID string `uri:"artifactId"`
}

type sessionArtifactsResponse struct {
	Artifacts []run.Artifact `json:"artifacts"`
}

type artifactResponse struct {
	Artifact run.Artifact `json:"artifact"`
}

func (r *handler) sessionArtifacts(ctx context.Context, args workspaceArgs) (sessionArtifactsResponse, error) {
	owner := auth.CurrentUser(ctx).ID
	if _, err := r.service.WorkspaceSelection(ctx, owner, args.SessionID); err != nil {
		return sessionArtifactsResponse{}, r.apiError(err)
	}
	items, err := r.service.ListSessionArtifacts(ctx, owner, args.SessionID)
	if items == nil {
		items = []run.Artifact{}
	}
	return sessionArtifactsResponse{Artifacts: items}, r.apiError(err)
}

func (r *handler) artifact(ctx context.Context, args artifactArgs) (artifactResponse, error) {
	item, _, err := r.service.GetArtifact(ctx, auth.CurrentUser(ctx).ID, args.ArtifactID)
	return artifactResponse{Artifact: item}, r.apiError(err)
}

func (r *handler) downloadArtifact(c *gin.Context) {
	ctx := c.Request.Context()
	inline := c.Query("inline") == "1"
	err := r.service.ReadArtifact(ctx, auth.CurrentUser(ctx).ID, c.Param("artifactId"), func(item run.Artifact, reader io.Reader) error {
		return writeFileContent(c, item.Name, item.MediaType, item.SizeBytes, inline, reader)
	})
	r.finishFileContent(c, err)
}

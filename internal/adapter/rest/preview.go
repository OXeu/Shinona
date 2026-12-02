package rest

import (
	"context"

	"github.com/OXeu/shinona/internal/adapter/preview"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/sandbox"
)

type previewPort struct {
	Port     int    `json:"port"`
	Address  string `json:"address"`
	Protocol string `json:"protocol"`
	Process  string `json:"process"`
}

type previewPortsResponse struct {
	Ports []previewPort `json:"ports"`
}

type previewAccessArgs struct {
	resourceID
	Port int `json:"port"`
}

type previewAccessResponse struct {
	Access preview.PreviewAccess `json:"access"`
}

func (r *handler) previewPorts(ctx context.Context, args resourceID) (previewPortsResponse, error) {
	owner := auth.CurrentUser(ctx).ID
	if _, err := r.service.WorkspaceSelection(ctx, owner, args.ID); err != nil {
		return previewPortsResponse{}, r.apiError(err)
	}
	if r.preview == nil {
		return previewPortsResponse{}, r.apiError(sandbox.ErrPreviewUnsupported)
	}
	items, err := r.preview.ListPorts(ctx, owner, args.ID)
	if err != nil {
		return previewPortsResponse{}, r.workspaceError(err)
	}
	ports := make([]previewPort, len(items))
	for i, item := range items {
		ports[i] = previewPort{Port: item.Port, Address: item.Address, Protocol: item.Protocol, Process: item.Process}
	}
	return previewPortsResponse{Ports: ports}, nil
}

func (r *handler) issuePreviewAccess(ctx context.Context, args previewAccessArgs) (previewAccessResponse, error) {
	if r.preview == nil {
		return previewAccessResponse{}, r.apiError(sandbox.ErrPreviewUnsupported)
	}
	access, err := r.preview.IssueAccess(ctx, auth.CurrentUser(ctx).ID, args.ID, args.Port)
	return previewAccessResponse{Access: access}, r.workspaceError(err)
}

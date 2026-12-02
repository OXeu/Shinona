package rest

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/chatops"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/pinagent"
)

func (r *handler) registerChatOpsRoutes(api *gin.RouterGroup) {
	api.GET("", endpoint(http.StatusOK, false, r.listChatOps))
	api.POST("", endpoint(http.StatusCreated, true, r.createChatOps))
	api.PATCH("/:channelId", endpoint(http.StatusOK, true, r.updateChatOps))
	api.POST("/:channelId/rotate", endpoint(http.StatusOK, false, r.rotateChatOps))
	api.DELETE("/:channelId", command(false, r.deleteChatOps))
}

type chatOpsResourceID struct {
	resourceID
	ChannelID string `uri:"channelId" json:"-"`
}

type chatOpsListResponse struct {
	Channels        []pinagent.ChatOpsChannel `json:"channels"`
	LongPollEnabled bool                      `json:"longPollEnabled"`
}

type chatOpsChannelResponse struct {
	Channel pinagent.ChatOpsChannel `json:"channel"`
}

func (r *handler) listChatOps(ctx context.Context, args resourceID) (chatOpsListResponse, error) {
	owner := auth.CurrentUser(ctx).ID
	if _, err := r.pinAgents.Agents.Get(ctx, owner, args.ID); err != nil {
		return chatOpsListResponse{}, r.apiError(err)
	}
	service := r.pinAgents.ChatOps
	channels, err := service.List(ctx, owner, args.ID)
	return chatOpsListResponse{Channels: nonNilSlice(channels), LongPollEnabled: service.EnableLongPoll}, r.apiError(err)
}

func (r *handler) createChatOps(ctx context.Context, args struct {
	resourceID
	chatops.CreateInput
}) (chatops.IssuedChannel, error) {
	channel, err := r.pinAgents.ChatOps.Create(ctx, auth.CurrentUser(ctx).ID, args.ID, args.CreateInput)
	return channel, r.apiError(err)
}

func (r *handler) updateChatOps(ctx context.Context, args struct {
	chatOpsResourceID
	chatops.UpdateInput
}) (chatOpsChannelResponse, error) {
	channel, err := r.pinAgents.ChatOps.Update(ctx, auth.CurrentUser(ctx).ID, args.ID, args.ChannelID, args.UpdateInput)
	return chatOpsChannelResponse{Channel: channel}, r.apiError(err)
}

func (r *handler) rotateChatOps(ctx context.Context, args chatOpsResourceID) (chatops.IssuedChannel, error) {
	channel, err := r.pinAgents.ChatOps.RotateToken(ctx, auth.CurrentUser(ctx).ID, args.ID, args.ChannelID)
	return channel, r.apiError(err)
}

func (r *handler) deleteChatOps(ctx context.Context, args chatOpsResourceID) error {
	return r.apiError(r.pinAgents.ChatOps.Delete(ctx, auth.CurrentUser(ctx).ID, args.ID, args.ChannelID))
}

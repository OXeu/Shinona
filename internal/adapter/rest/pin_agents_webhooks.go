package rest

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/webhook"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/pinagent"
)

func (r *handler) registerWebhookRoutes(api *gin.RouterGroup) {
	api.GET("/pin-agents/:id/webhooks", endpoint(http.StatusOK, false, r.listWebhooks))
	api.POST("/pin-agents/:id/webhooks", endpoint(http.StatusCreated, true, r.createWebhook))
	api.PATCH("/pin-agents/:id/webhooks/:webhookId", endpoint(http.StatusOK, true, r.updateWebhook))
	api.POST("/pin-agents/:id/webhooks/:webhookId/rotate", endpoint(http.StatusOK, false, r.rotateWebhook))
	api.DELETE("/pin-agents/:id/webhooks/:webhookId", command(false, r.deleteWebhook))
}

type pinWebhooksResponse struct {
	Webhooks []pinagent.Webhook `json:"webhooks"`
}

type pinWebhookResponse struct {
	Webhook pinagent.Webhook `json:"webhook"`
}

type issuedWebhookResponse struct {
	pinWebhookResponse
	URL    string `json:"url"`
	Secret string `json:"secret,omitempty"`
}

type webhookResourceID struct {
	resourceID
	WebhookID string `uri:"webhookId" json:"-"`
}

func (r *handler) listWebhooks(ctx context.Context, args resourceID) (pinWebhooksResponse, error) {
	owner := auth.CurrentUser(ctx).ID
	if _, err := r.pinAgents.Agents.Store.GetPinAgent(ctx, owner, args.ID); err != nil {
		return pinWebhooksResponse{}, r.apiError(err)
	}
	hooks, err := r.pinAgents.Webhooks.List(ctx, owner, args.ID)
	return pinWebhooksResponse{Webhooks: nonNilSlice(hooks)}, r.apiError(err)
}

func (r *handler) createWebhook(ctx context.Context, args struct {
	resourceID
	webhook.CreateInput
}) (issuedWebhookResponse, error) {
	hook, err := r.pinAgents.Webhooks.Create(ctx, auth.CurrentUser(ctx).ID, args.ID, args.CreateInput)
	return issuedWebhookResponse{pinWebhookResponse{hook.Webhook}, hook.URL, hook.Secret}, r.apiError(err)
}

func (r *handler) updateWebhook(ctx context.Context, args struct {
	webhookResourceID
	webhook.UpdateInput
}) (pinWebhookResponse, error) {
	hook, err := r.pinAgents.Webhooks.Update(ctx, auth.CurrentUser(ctx).ID, args.ID, args.WebhookID, args.UpdateInput)
	return pinWebhookResponse{Webhook: hook}, r.apiError(err)
}

func (r *handler) rotateWebhook(ctx context.Context, args webhookResourceID) (issuedWebhookResponse, error) {
	hook, err := r.pinAgents.Webhooks.Rotate(ctx, auth.CurrentUser(ctx).ID, args.ID, args.WebhookID)
	return issuedWebhookResponse{pinWebhookResponse{hook.Webhook}, hook.URL, hook.Secret}, r.apiError(err)
}

func (r *handler) deleteWebhook(ctx context.Context, args webhookResourceID) error {
	return r.apiError(r.pinAgents.Webhooks.Delete(ctx, auth.CurrentUser(ctx).ID, args.ID, args.WebhookID, true))
}

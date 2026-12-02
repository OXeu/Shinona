package rest

import (
	"cmp"
	"context"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/notify"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/pinagent"
)

func (r *handler) registerNotificationRoutes(api *gin.RouterGroup) {
	api.GET("/notifications/channels", read(r.listNotificationChannels))
	api.POST("/notifications/channels", endpoint(http.StatusCreated, true, r.createNotificationChannel))
	api.PUT("/notifications/channels/:channelId", endpoint(http.StatusOK, true, r.updateNotificationChannel))
	api.DELETE("/notifications/channels/:channelId", command(false, r.deleteNotificationChannel))
	api.POST("/notifications/channels/:channelId/test", endpoint(http.StatusOK, false, r.testNotificationChannel))
	api.GET("/notifications/preferences", read(r.notificationPreferences))
	api.PUT("/notifications/preferences", endpoint(http.StatusOK, true, r.saveNotificationPreferences))
	api.GET("/notifications/web-push", read(r.webPushStatus))
	api.POST("/notifications/web-push/subscriptions", endpoint(http.StatusCreated, true, r.subscribeWebPush))
	api.POST("/notifications/web-push/unsubscribe", command(true, r.unsubscribeWebPush))
	api.DELETE("/notifications/web-push/subscriptions/:subscriptionId", command(false, r.deleteWebPushSubscription))
	api.POST("/notifications/web-push/test", command(false, r.testWebPush))
	api.GET("/notifications", endpoint(http.StatusOK, false, r.listNotifications))
	api.POST("/notifications/:notificationId/read", command(false, r.markNotificationRead))
	api.POST("/notifications/read-all", command(false, r.markAllNotificationsRead))
	api.DELETE("/notifications/:notificationId", command(false, r.deleteNotification))
}

type notificationChannelsResponse struct {
	Channels []pinagent.NotificationChannel `json:"channels"`
}

type notificationChannelResponse struct {
	Channel pinagent.NotificationChannel `json:"channel"`
}

type notificationPreferencesResponse struct {
	Preferences pinagent.NotificationPreferences `json:"preferences"`
}

type notificationsResponse struct {
	Notifications []pinagent.Notification `json:"notifications"`
	UnreadCount   int64                   `json:"unreadCount"`
}

type notificationChannelID struct {
	ID string `uri:"channelId" json:"-"`
}

type notificationID struct {
	ID string `uri:"notificationId" json:"-"`
}

func (r *handler) listNotificationChannels(ctx context.Context) (notificationChannelsResponse, error) {
	channels, err := r.pinAgents.Notifications.ListChannels(ctx, auth.CurrentUser(ctx).ID)
	return notificationChannelsResponse{Channels: nonNilSlice(channels)}, r.apiError(err)
}

func (r *handler) createNotificationChannel(ctx context.Context, args struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Endpoint string `json:"endpoint"`
	Secret   string `json:"secret"`
	Target   string `json:"target"`
	Enabled  *bool  `json:"enabled"`
}) (notificationChannelResponse, error) {
	enabled := args.Enabled == nil || *args.Enabled
	channel, err := r.pinAgents.Notifications.CreateChannel(ctx, auth.CurrentUser(ctx).ID, notify.CreateChannelInput{
		Name: args.Name, Kind: args.Kind, Endpoint: args.Endpoint, Secret: args.Secret, Target: args.Target, Enabled: enabled,
	})
	return notificationChannelResponse{Channel: channel}, r.apiError(err)
}

func (r *handler) updateNotificationChannel(ctx context.Context, args struct {
	notificationChannelID
	Name        *string `json:"name"`
	Kind        *string `json:"kind"`
	Endpoint    *string `json:"endpoint"`
	Secret      *string `json:"secret"`
	ClearSecret bool    `json:"clearSecret"`
	Target      *string `json:"target"`
	Enabled     *bool   `json:"enabled"`
}) (notificationChannelResponse, error) {
	if args.ClearSecret {
		args.Secret = new("")
	}
	channel, err := r.pinAgents.Notifications.UpdateChannel(ctx, auth.CurrentUser(ctx).ID, args.ID, notify.UpdateChannelInput{
		Name: args.Name, Kind: args.Kind, Endpoint: args.Endpoint, Secret: args.Secret, Target: args.Target, Enabled: args.Enabled,
	})
	return notificationChannelResponse{Channel: channel}, r.apiError(err)
}

func (r *handler) deleteNotificationChannel(ctx context.Context, args notificationChannelID) error {
	return r.apiError(r.pinAgents.Notifications.DeleteChannel(ctx, auth.CurrentUser(ctx).ID, args.ID))
}

func (r *handler) testNotificationChannel(ctx context.Context, args notificationChannelID) (notificationChannelResponse, error) {
	channel, err := r.pinAgents.Notifications.TestChannel(ctx, auth.CurrentUser(ctx).ID, args.ID)
	return notificationChannelResponse{Channel: channel}, r.apiError(err)
}

func (r *handler) notificationPreferences(ctx context.Context) (notificationPreferencesResponse, error) {
	prefs, err := r.pinAgents.Notifications.GetPreferences(ctx, auth.CurrentUser(ctx).ID)
	return notificationPreferencesResponse{Preferences: prefs}, r.apiError(err)
}

func (r *handler) saveNotificationPreferences(ctx context.Context, args struct {
	QuietHoursEnabled   bool   `json:"quietHoursEnabled"`
	QuietStart          string `json:"quietStart"`
	QuietEnd            string `json:"quietEnd"`
	Timezone            string `json:"timezone"`
	MinExternalSeverity string `json:"minExternalSeverity"`
}) (notificationPreferencesResponse, error) {
	prefs, err := r.pinAgents.Notifications.SavePreferences(ctx, auth.CurrentUser(ctx).ID, pinagent.NotificationPreferences{
		QuietHoursEnabled: args.QuietHoursEnabled, QuietStart: args.QuietStart, QuietEnd: args.QuietEnd,
		Timezone: args.Timezone, MinExternalSeverity: args.MinExternalSeverity,
	})
	return notificationPreferencesResponse{Preferences: prefs}, r.apiError(err)
}

type webPushSubscriptionResponse struct {
	Subscription pinagent.WebPushSubscription `json:"subscription"`
}

func (r *handler) webPushStatus(ctx context.Context) (notify.WebPushStatus, error) {
	status, err := r.pinAgents.Notifications.WebPushStatus(ctx, auth.CurrentUser(ctx).ID)
	return status, r.apiError(err)
}

func (r *handler) subscribeWebPush(ctx context.Context, input notify.SubscribeWebPushInput) (webPushSubscriptionResponse, error) {
	subscription, err := r.pinAgents.Notifications.SubscribeWebPush(ctx, auth.CurrentUser(ctx).ID, input)
	return webPushSubscriptionResponse{Subscription: subscription}, r.apiError(err)
}

func (r *handler) unsubscribeWebPush(ctx context.Context, args struct {
	Endpoint string `json:"endpoint"`
}) error {
	return r.apiError(r.pinAgents.Notifications.UnsubscribeWebPush(ctx, auth.CurrentUser(ctx).ID, args.Endpoint))
}

func (r *handler) deleteWebPushSubscription(ctx context.Context, args struct {
	ID string `uri:"subscriptionId" json:"-"`
}) error {
	return r.apiError(r.pinAgents.Notifications.DeleteWebPushSubscription(ctx, auth.CurrentUser(ctx).ID, args.ID))
}

func (r *handler) testWebPush(ctx context.Context, _ struct{}) error {
	return r.apiError(r.pinAgents.Notifications.TestWebPush(ctx, auth.CurrentUser(ctx).ID))
}

func (r *handler) listNotifications(ctx context.Context, args struct {
	Unread bool `form:"unread"`
	Limit  int  `form:"limit" binding:"omitempty,min=1"`
}) (notificationsResponse, error) {
	owner := auth.CurrentUser(ctx).ID
	items, err := r.pinAgents.Notifications.ListNotifications(ctx, owner, args.Unread, min(cmp.Or(args.Limit, 50), 100))
	if err != nil {
		return notificationsResponse{}, r.apiError(err)
	}
	unread, err := r.pinAgents.Notifications.CountUnread(ctx, owner)
	return notificationsResponse{Notifications: nonNilSlice(items), UnreadCount: unread}, r.apiError(err)
}

func (r *handler) markNotificationRead(ctx context.Context, args notificationID) error {
	return r.apiError(r.pinAgents.Notifications.MarkRead(ctx, auth.CurrentUser(ctx).ID, args.ID))
}

func (r *handler) markAllNotificationsRead(ctx context.Context, _ struct{}) error {
	return r.apiError(r.pinAgents.Notifications.MarkAllRead(ctx, auth.CurrentUser(ctx).ID))
}

func (r *handler) deleteNotification(ctx context.Context, args notificationID) error {
	return r.apiError(r.pinAgents.Notifications.DeleteNotification(ctx, auth.CurrentUser(ctx).ID, args.ID))
}

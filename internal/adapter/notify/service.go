// Package notify stores account notifications and delivers them to configured channels.
package notify

import (
	"cmp"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/OXeu/shinona/internal/keylock"
	"github.com/OXeu/shinona/internal/pinagent"
)

const (
	statusInAppOnly      = "in_app_only"
	statusQuietHours     = "suppressed_quiet_hours"
	statusSilenced       = "silenced"
	statusSent           = "sent"
	statusFailed         = "failed"
	statusPartialFailure = "partial_failure"
)

type AgentLookup interface {
	GetPinAgent(ctx context.Context, owner, id string) (pinagent.Agent, error)
}

type Service struct {
	Channels              pinagent.NotificationChannelStore
	Notifications         pinagent.NotificationStore
	Agents                AgentLookup
	WebPush               pinagent.WebPushStore
	VAPIDPublicKey        string
	VAPIDPrivateKey       string `json:"-"`
	VAPIDSubject          string
	AllowPrivateEndpoints bool
	AllowPrivateForOwner  func(context.Context, string) bool
	Origin                func() string
	Now                   func() time.Time

	// OnSilence runs after the in-app audit entry is saved.
	OnSilence func(ctx context.Context, notification pinagent.Notification) error

	// SMTPDialContext optionally overrides the SMTP dialer when private endpoints are allowed.
	SMTPDialContext func(ctx context.Context, network, address string) (net.Conn, error)

	smtpTLSRoots   *x509.CertPool
	channelChanges keylock.Locks[channelKey]
}

type channelKey struct{ owner, id string }

type DispatchInput struct {
	PinAgentID    string
	SessionID     string
	ScheduleID    string
	ScheduleRunID string
	Event         string
	Severity      string
	Title         string
	Body          string
	Source        string
	SessionURL    string
	ChannelNames  []string // Channel names or IDs.
	External      bool     // Deliver to all enabled channels when ChannelNames is empty.
	Silenced      bool
	Artifacts     []ArtifactSummary
}

func (s *Service) ListNotifications(ctx context.Context, owner string, unreadOnly bool, limit int) ([]pinagent.Notification, error) {
	return s.Notifications.ListNotifications(ctx, owner, unreadOnly, limit)
}

func (s *Service) CountUnread(ctx context.Context, owner string) (int64, error) {
	return s.Notifications.CountUnreadNotifications(ctx, owner)
}

func (s *Service) MarkRead(ctx context.Context, owner, id string) error {
	return s.Notifications.MarkNotificationRead(ctx, owner, id, s.now())
}

func (s *Service) MarkAllRead(ctx context.Context, owner string) error {
	return s.Notifications.MarkAllNotificationsRead(ctx, owner, s.now())
}

func (s *Service) DeleteNotification(ctx context.Context, owner, id string) error {
	return s.Notifications.DeleteNotification(ctx, owner, id)
}

func (s *Service) TestChannel(ctx context.Context, owner, id string) (pinagent.NotificationChannel, error) {
	ch, err := s.Channels.GetNotificationChannel(ctx, owner, id)
	if err != nil {
		return pinagent.NotificationChannel{}, err
	}
	deliveryCtx, stopDelivery := context.WithTimeout(ctx, deliveryTimeout)
	defer stopDelivery()
	result := s.deliver(deliveryCtx, ch, deliveryMessage{
		Event: "notification.test", Title: "Shinona test notification", Body: "This channel can receive notifications.",
		Severity: severityInfo, Source: "system", CreatedAt: s.now(),
	})
	writeCtx, stopWrite := context.WithTimeout(context.WithoutCancel(ctx), deliveryWriteTimeout)
	defer stopWrite()
	saved, writeErr := s.recordDelivery(writeCtx, result)
	return redactChannel(saved), errors.Join(result.err, writeErr)
}

// Dispatch saves one in-app entry with the final external delivery status.
// Provider failures are reflected in the saved status and channel health.
func (s *Service) Dispatch(ctx context.Context, owner string, input DispatchInput) (pinagent.Notification, error) {
	n := pinagent.Notification{
		ID: uuid.New().String(), OwnerID: owner, PinAgentID: input.PinAgentID,
		SessionID: input.SessionID, ScheduleID: input.ScheduleID, ScheduleRunID: input.ScheduleRunID,
		Severity: cmp.Or(input.Severity, severityInfo), Title: strings.TrimSpace(input.Title),
		Body:   s.bodyWithArtifacts(input.Body, input.Artifacts),
		Source: cmp.Or(input.Source, "system"), Silenced: input.Silenced, CreatedAt: s.now(),
	}
	if owner == "" || n.Title == "" || severityRank(n.Severity) < 0 {
		return pinagent.Notification{}, fmt.Errorf("%w: owner, title, and valid severity are required", pinagent.ErrInvalid)
	}
	plan, planErr := s.planDelivery(ctx, &n, input)
	if plan.total() == 0 {
		saved, err := s.Notifications.CreateNotification(ctx, n)
		return saved, errors.Join(planErr, err)
	}

	message := deliveryMessage{
		Event: cmp.Or(input.Event, "notification"), Severity: n.Severity, Title: n.Title,
		Body: n.Body, Source: n.Source, SessionURL: cmp.Or(input.SessionURL, s.sessionURL(n.SessionID)), CreatedAt: n.CreatedAt,
	}
	results, pushes := s.deliverAll(ctx, plan, &n, message)
	// Give bookkeeping a bounded opportunity to finish if the caller canceled during delivery.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), deliveryWriteTimeout)
	defer cancel()
	saved, err := s.Notifications.CreateNotification(writeCtx, n)
	for _, result := range results {
		_, writeErr := s.recordDelivery(writeCtx, result)
		err = errors.Join(err, writeErr)
	}
	for _, result := range pushes {
		err = errors.Join(err, s.recordWebPushDelivery(writeCtx, owner, result))
	}
	return saved, errors.Join(err, planErr)
}

type deliveryPlan struct {
	channels      []pinagent.NotificationChannel
	subscriptions []pinagent.WebPushSubscription
}

func (plan deliveryPlan) total() int {
	return len(plan.channels) + len(plan.subscriptions)
}

func (s *Service) planDelivery(ctx context.Context, n *pinagent.Notification, input DispatchInput) (deliveryPlan, error) {
	var plan deliveryPlan
	n.DeliveryStatus = statusInAppOnly
	if n.Silenced {
		n.DeliveryStatus = statusSilenced
		return plan, nil
	}
	if !input.External && len(input.ChannelNames) == 0 {
		return plan, nil
	}
	prefs, err := s.GetPreferences(ctx, n.OwnerID)
	if err != nil {
		n.DeliveryStatus = statusFailed
		return plan, err
	}
	if IsQuiet(prefs, n.CreatedAt) && n.Severity != severityUrgent {
		n.DeliveryStatus = statusQuietHours
		return plan, nil
	}
	if severityRank(n.Severity) < severityRank(prefs.MinExternalSeverity) {
		return plan, nil
	}
	plan.channels, err = s.resolveChannels(ctx, n.OwnerID, input.ChannelNames)
	if err == nil && s.webPushEnabled() {
		plan.subscriptions, err = s.WebPush.ListWebPushSubscriptions(ctx, n.OwnerID)
	}
	if err != nil {
		n.DeliveryStatus = statusFailed
	}
	return plan, err
}

func (s *Service) resolveChannels(ctx context.Context, owner string, names []string) ([]pinagent.NotificationChannel, error) {
	if len(names) == 0 {
		if s.Channels == nil {
			return nil, nil
		}
		all, err := s.Channels.ListNotificationChannels(ctx, owner)
		if err != nil {
			return nil, err
		}
		var enabled []pinagent.NotificationChannel
		for _, ch := range all {
			if ch.Enabled {
				enabled = append(enabled, ch)
			}
		}
		return enabled, nil
	}

	found := make([]pinagent.NotificationChannel, 0, len(names))
	seen := make(map[string]bool)
	for _, name := range names {
		ch, err := s.resolveChannel(ctx, owner, strings.TrimSpace(name))
		if err != nil {
			return nil, err
		}
		if !seen[ch.ID] {
			found = append(found, ch)
			seen[ch.ID] = true
		}
	}
	return found, nil
}

func (s *Service) resolveChannel(ctx context.Context, owner, name string) (pinagent.NotificationChannel, error) {
	if s.Channels == nil {
		return pinagent.NotificationChannel{}, pinagent.ErrNotFound
	}
	ch, err := s.Channels.GetNotificationChannel(ctx, owner, name)
	if errors.Is(err, pinagent.ErrNotFound) {
		ch, err = s.Channels.GetNotificationChannelByName(ctx, owner, name)
	}
	if err != nil {
		return pinagent.NotificationChannel{}, err
	}
	if !ch.Enabled {
		return pinagent.NotificationChannel{}, pinagent.ErrDisabled
	}
	return ch, nil
}

func (s *Service) deliverAll(
	ctx context.Context, plan deliveryPlan, n *pinagent.Notification, message deliveryMessage,
) ([]deliveryResult, []webPushResult) {
	ctx, cancel := context.WithTimeout(ctx, deliveryTimeout)
	defer cancel()
	var pushes []webPushResult
	var pushDelivery sync.WaitGroup
	if len(plan.subscriptions) != 0 {
		payload := webPushMessage{Title: n.Title, Body: n.Body, Severity: n.Severity, URL: message.SessionURL, NotificationID: n.ID}
		pushDelivery.Go(func() { pushes = s.deliverWebPush(ctx, plan.subscriptions, payload) })
	}

	results := make([]deliveryResult, 0, len(plan.channels))
	delivered := 0
	for _, ch := range plan.channels {
		if ctx.Err() != nil {
			break
		}
		result := s.deliver(ctx, ch, message)
		results = append(results, result)
		n.Channels = append(n.Channels, ch.Name)
		if result.err == nil {
			delivered++
		}
	}
	pushDelivery.Wait()
	for _, result := range pushes {
		if result.err == nil {
			delivered++
		}
	}
	switch delivered {
	case plan.total():
		n.DeliveryStatus = statusSent
	case 0:
		n.DeliveryStatus = statusFailed
	default:
		n.DeliveryStatus = statusPartialFailure
	}
	return results, pushes
}

func (s *Service) recordDelivery(ctx context.Context, result deliveryResult) (pinagent.NotificationChannel, error) {
	ch := result.channel
	release, err := s.channelChanges.Acquire(ctx, channelKey{ch.OwnerID, ch.ID}, false)
	if err != nil {
		return pinagent.NotificationChannel{}, err
	}
	defer release()
	current, err := s.Channels.GetNotificationChannel(ctx, ch.OwnerID, ch.ID)
	if errors.Is(err, pinagent.ErrNotFound) {
		return pinagent.NotificationChannel{}, nil
	}
	if err != nil || !sameDeliveryConfig(current, ch) {
		return current, err
	}
	if current.LastSentAt != nil && result.sentAt.Before(*current.LastSentAt) {
		return current, nil
	}
	if result.err == nil {
		current.LastSentAt = new(result.sentAt)
		current.LastError = ""
	} else {
		current.LastError = result.err.Error()
	}
	return s.Channels.UpdateNotificationChannel(ctx, current)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) sessionURL(sessionID string) string {
	if sessionID == "" || s.Origin == nil {
		return ""
	}
	origin := strings.TrimRight(s.Origin(), "/")
	if origin == "" {
		return ""
	}
	return origin + "/sessions/" + url.PathEscape(sessionID)
}

func (s *Service) allowsPrivate(ctx context.Context, owner string) bool {
	return s.AllowPrivateEndpoints || (owner != "" && s.AllowPrivateForOwner != nil && s.AllowPrivateForOwner(ctx, owner))
}

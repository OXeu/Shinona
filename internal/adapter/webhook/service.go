// Package webhook manages webhook triggers for Pin Agents.
package webhook

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/OXeu/shinona/internal/keylock"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

const (
	DefaultTimeoutSeconds int64 = 3600
	DefaultMaxCalls       int64 = 1
	MaxBodyBytes          int64 = 256 << 10
	MaxNameRunes                = 80
)

const (
	hookPath        = "/api/pin-agents/hooks/"
	secretNone      = "none"
	secretBearer    = "bearer"
	secretHMAC      = "hmac"
	reasonExpired   = "expired"
	reasonCallLimit = "call_limit_reached"
)

type TurnSubmitter interface {
	SubmitSystem(ctx context.Context, owner, sessionID, text string, system run.SystemMessage, options run.Options) (run.Run, error)
}

type CreateInput struct {
	Name           string
	TimeoutSeconds *int64
	MaxCalls       *int64
	SecretMode     string
}

type UpdateInput struct {
	Name           *string
	TimeoutSeconds *int64
	MaxCalls       *int64
}

type IssuedWebhook struct {
	Webhook pinagent.Webhook
	URL     string
	Secret  string
}

type Service struct {
	Agents        pinagent.AgentStore
	Webhooks      pinagent.WebhookStore
	Submitter     TurnSubmitter
	Origin        func() string
	SweepInterval time.Duration
	Now           func() time.Time
	Logger        *slog.Logger

	// Protect read-modify-write operations on a webhook within this service.
	mutations keylock.Locks[string]
}

func (s *Service) List(ctx context.Context, owner, pinAgentID string) ([]pinagent.Webhook, error) {
	return s.Webhooks.ListWebhooks(ctx, owner, pinAgentID)
}

func (s *Service) Get(ctx context.Context, owner, pinAgentID, webhookID string) (pinagent.Webhook, error) {
	hook, err := s.Webhooks.GetWebhook(ctx, owner, webhookID)
	if err != nil {
		return pinagent.Webhook{}, err
	}
	if hook.PinAgentID != pinAgentID {
		return pinagent.Webhook{}, pinagent.ErrNotFound
	}
	return hook, nil
}

func (s *Service) Create(ctx context.Context, owner, pinAgentID string, input CreateInput) (IssuedWebhook, error) {
	if _, err := s.Agents.GetPinAgent(ctx, owner, pinAgentID); err != nil {
		return IssuedWebhook{}, err
	}
	return s.create(ctx, owner, pinAgentID, input)
}

func (s *Service) create(ctx context.Context, owner, pinAgentID string, input CreateInput) (IssuedWebhook, error) {
	hook := pinagent.Webhook{
		ID: uuid.NewString(), OwnerID: owner, PinAgentID: pinAgentID, MaxCalls: DefaultMaxCalls, SecretMode: input.SecretMode,
	}
	if hook.SecretMode == "" {
		hook.SecretMode = secretNone
	}
	switch hook.SecretMode {
	case secretNone, secretBearer, secretHMAC:
	default:
		return IssuedWebhook{}, fmt.Errorf("%w: secret_mode must be none, bearer, or hmac", pinagent.ErrInvalid)
	}
	if input.TimeoutSeconds == nil {
		input.TimeoutSeconds = new(DefaultTimeoutSeconds)
	}
	update := UpdateInput{Name: &input.Name, TimeoutSeconds: input.TimeoutSeconds, MaxCalls: input.MaxCalls}
	if err := s.applyUpdate(&hook, update); err != nil {
		return IssuedWebhook{}, err
	}
	token, hash := pinagent.GenerateToken("whk_")
	hook.TokenHash = hash
	if hook.SecretMode != secretNone {
		hook.Secret, _ = pinagent.GenerateToken("")
	}
	created, err := s.Webhooks.CreateWebhook(ctx, hook)
	if err != nil {
		return IssuedWebhook{}, err
	}
	return s.issued(created, token), nil
}

func (s *Service) Update(ctx context.Context, owner, pinAgentID, webhookID string, input UpdateInput) (pinagent.Webhook, error) {
	release, err := s.mutations.Acquire(ctx, webhookID, false)
	if err != nil {
		return pinagent.Webhook{}, err
	}
	defer release()
	hook, err := s.Get(ctx, owner, pinAgentID, webhookID)
	if err != nil {
		return pinagent.Webhook{}, err
	}
	if err := s.applyUpdate(&hook, input); err != nil {
		return pinagent.Webhook{}, err
	}
	return s.Webhooks.UpdateWebhook(ctx, hook)
}

func (s *Service) applyUpdate(hook *pinagent.Webhook, input UpdateInput) error {
	if input.Name != nil {
		hook.Name = strings.TrimSpace(*input.Name)
		if hook.Name == "" || utf8.RuneCountInString(hook.Name) > MaxNameRunes {
			return fmt.Errorf("%w: name must have 1 to %d characters", pinagent.ErrInvalid, MaxNameRunes)
		}
	}
	if input.MaxCalls != nil {
		maxCalls := *input.MaxCalls
		if maxCalls < 0 || (maxCalls > 0 && maxCalls <= hook.CallCount) {
			return fmt.Errorf("%w: max_calls must be zero or greater than the call count", pinagent.ErrInvalid)
		}
		hook.MaxCalls = maxCalls
	}
	if input.TimeoutSeconds != nil {
		expires, err := expirationAt(s.now(), *input.TimeoutSeconds)
		if err != nil {
			return err
		}
		hook.TimeoutSeconds, hook.ExpiresAt = *input.TimeoutSeconds, expires
	}
	return nil
}

func expirationAt(now time.Time, seconds int64) (*time.Time, error) {
	if seconds == 0 {
		return nil, nil
	}
	if seconds < 0 || now.Unix() > math.MaxInt64-seconds {
		return nil, fmt.Errorf("%w: timeout_seconds is out of range", pinagent.ErrInvalid)
	}
	expires := time.Unix(now.Unix()+seconds, int64(now.Nanosecond())).UTC()
	// The stores and JSON responses need an expiration with a four-digit year.
	if !expires.After(now) || expires.Year() > 9999 {
		return nil, fmt.Errorf("%w: timeout_seconds is out of range", pinagent.ErrInvalid)
	}
	return &expires, nil
}

func (s *Service) Rotate(ctx context.Context, owner, pinAgentID, webhookID string) (IssuedWebhook, error) {
	release, err := s.mutations.Acquire(ctx, webhookID, false)
	if err != nil {
		return IssuedWebhook{}, err
	}
	defer release()
	if _, err := s.Get(ctx, owner, pinAgentID, webhookID); err != nil {
		return IssuedWebhook{}, err
	}
	token, hash := pinagent.GenerateToken("whk_")
	hook, err := s.Webhooks.RotateWebhook(ctx, owner, webhookID, hash)
	if err != nil {
		return IssuedWebhook{}, err
	}
	// The store rotates only the token hash. Revoke the old URL before changing the secret.
	if hook.SecretMode != secretNone {
		hook.Secret, _ = pinagent.GenerateToken("")
		hook, err = s.Webhooks.UpdateWebhook(ctx, hook)
		if err != nil {
			return IssuedWebhook{}, err
		}
	}
	return s.issued(hook, token), nil
}

func (s *Service) Delete(ctx context.Context, owner, pinAgentID, webhookID string, notifyAgent bool) error {
	release, err := s.mutations.Acquire(ctx, webhookID, false)
	if err != nil {
		return err
	}
	hook, err := s.Get(ctx, owner, pinAgentID, webhookID)
	if err == nil {
		err = s.Webhooks.DeleteWebhook(ctx, owner, webhookID)
	}
	release()
	if err == nil && notifyAgent {
		s.notifyDestroyed(ctx, hook, "deleted")
	}
	return err
}

func (s *Service) notifyDestroyed(ctx context.Context, hook pinagent.Webhook, reason string) {
	agent, err := s.Agents.GetPinAgent(ctx, hook.OwnerID, hook.PinAgentID)
	if err != nil {
		if !errors.Is(err, pinagent.ErrNotFound) {
			s.logger().ErrorContext(ctx, "load Pin Agent for webhook destruction", "webhook_id", hook.ID, "error", err)
		}
		return
	}

	text := fmt.Sprintf("Webhook %q (id: %s) has been destroyed (reason: %s). "+
		"If you configured a crontab entry or scheduled trigger for this webhook, remove it or create a new webhook.",
		hook.Name, hook.ID, reason)
	message := run.SystemMessage{
		Kind: "webhook-destroyed", Title: hook.Name, Reason: reason, Source: "webhook",
		WebhookID: hook.ID, WebhookName: hook.Name, CallCount: hook.CallCount, MaxCalls: hook.MaxCalls,
	}
	if _, err := s.Submitter.SubmitSystem(ctx, hook.OwnerID, agent.SessionID, text, message, agent.RunOptions()); err != nil {
		s.logger().ErrorContext(ctx, "submit webhook destruction notice", "webhook_id", hook.ID, "reason", reason, "error", err)
	}
}

func (s *Service) issued(hook pinagent.Webhook, token string) IssuedWebhook {
	var origin string
	if s.Origin != nil {
		origin = strings.TrimRight(s.Origin(), "/")
	}
	return IssuedWebhook{Webhook: hook, URL: origin + hookPath + token, Secret: hook.Secret}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

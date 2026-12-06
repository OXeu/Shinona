package notify

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"unicode/utf8"
	"uuid"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
	"github.com/OXeu/shinona/internal/pinagent"
)

const (
	kindWebhook  = "webhook"
	kindFeishu   = "feishu"
	kindTelegram = "telegram"
	kindSlack    = "slack"
	kindDiscord  = "discord"
	kindResend   = "email_resend"
	kindSMTP     = "email_smtp"

	telegramEndpoint = "https://api.telegram.org"
)

type CreateChannelInput struct {
	Name     string
	Kind     string
	Endpoint string
	Secret   string `json:"-"`
	Target   string
	Enabled  bool
}

type UpdateChannelInput struct {
	Name     *string
	Kind     *string
	Endpoint *string
	Secret   *string `json:"-"` // An explicit empty string clears an optional secret.
	Target   *string
	Enabled  *bool
}

func (s *Service) ListChannels(ctx context.Context, owner string) ([]pinagent.NotificationChannel, error) {
	channels, err := s.Channels.ListNotificationChannels(ctx, owner)
	if err != nil {
		return nil, err
	}
	redacted := make([]pinagent.NotificationChannel, len(channels))
	for i, ch := range channels {
		redacted[i] = redactChannel(ch)
	}
	return redacted, nil
}

func (s *Service) GetChannel(ctx context.Context, owner, id string) (pinagent.NotificationChannel, error) {
	ch, err := s.Channels.GetNotificationChannel(ctx, owner, id)
	return redactChannel(ch), err
}

func (s *Service) CreateChannel(ctx context.Context, owner string, input CreateChannelInput) (pinagent.NotificationChannel, error) {
	ch := pinagent.NotificationChannel{
		ID: uuid.New().String(), OwnerID: owner, Name: input.Name, Kind: input.Kind, Endpoint: input.Endpoint,
		Secret: input.Secret, Target: input.Target, Enabled: input.Enabled,
	}
	if err := s.validateChannel(ctx, &ch); err != nil {
		return pinagent.NotificationChannel{}, err
	}
	saved, err := s.Channels.CreateNotificationChannel(ctx, ch)
	return redactChannel(saved), err
}

func (s *Service) UpdateChannel(
	ctx context.Context, owner, id string, input UpdateChannelInput,
) (pinagent.NotificationChannel, error) {
	release, err := s.channelChanges.Acquire(ctx, channelKey{owner, id}, false)
	if err != nil {
		return pinagent.NotificationChannel{}, err
	}
	defer release()

	ch, err := s.Channels.GetNotificationChannel(ctx, owner, id)
	if err != nil {
		return pinagent.NotificationChannel{}, err
	}
	updated := input.apply(ch)
	if err := s.validateChannel(ctx, &updated); err != nil {
		return pinagent.NotificationChannel{}, err
	}
	if err := requireFreshSecret(ch, updated, input.Secret); err != nil {
		return pinagent.NotificationChannel{}, err
	}
	if !sameDeliveryConfig(ch, updated) {
		updated.LastError, updated.LastSentAt = "", nil
	}
	saved, err := s.Channels.UpdateNotificationChannel(ctx, updated)
	return redactChannel(saved), err
}

func (s *Service) DeleteChannel(ctx context.Context, owner, id string) error {
	release, err := s.channelChanges.Acquire(ctx, channelKey{owner, id}, false)
	if err != nil {
		return err
	}
	defer release()
	return s.Channels.DeleteNotificationChannel(ctx, owner, id)
}

func (input UpdateChannelInput) apply(ch pinagent.NotificationChannel) pinagent.NotificationChannel {
	if input.Name != nil {
		ch.Name = *input.Name
	}
	if input.Kind != nil {
		ch.Kind = *input.Kind
	}
	if input.Endpoint != nil {
		ch.Endpoint = *input.Endpoint
	}
	if input.Secret != nil {
		ch.Secret = *input.Secret
	}
	if input.Target != nil {
		ch.Target = *input.Target
	}
	if input.Enabled != nil {
		ch.Enabled = *input.Enabled
	}
	return ch
}

func (s *Service) validateChannel(ctx context.Context, ch *pinagent.NotificationChannel) error {
	ch.Name = strings.TrimSpace(ch.Name)
	if ch.Name == "" || !utf8.ValidString(ch.Name) || utf8.RuneCountInString(ch.Name) > 80 {
		return fmt.Errorf("%w: channel name must contain 1 to 80 characters", pinagent.ErrInvalid)
	}
	ch.Kind = strings.TrimSpace(ch.Kind)
	switch ch.Kind {
	case kindWebhook, kindFeishu, kindTelegram, kindSlack, kindDiscord:
	case kindResend, kindSMTP:
		if _, err := emailTargetFor(ch.Kind, ch.Target); err != nil {
			return err
		}
		if err := validateEmailSecret(ch.Kind, ch.Secret); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%w: unknown notification channel kind", pinagent.ErrInvalid)
	}
	endpoint, err := s.endpointURL(ctx, ch.OwnerID, ch.Kind, ch.Endpoint)
	if err != nil {
		return err
	}
	ch.Endpoint = endpoint.String()
	ch.Target = strings.TrimSpace(ch.Target)
	if ch.Kind == kindTelegram {
		if ch.Target == "" || !validTelegramToken(ch.Secret) {
			return fmt.Errorf("%w: Telegram requires a chat ID and a bot token", pinagent.ErrInvalid)
		}
	}
	ch.HasSecret = ch.Secret != ""
	return nil
}

func validTelegramToken(secret string) bool {
	const tokenCharacters = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789:_-"
	return secret != "" && strings.Trim(secret, tokenCharacters) == ""
}

func (s *Service) endpointURL(ctx context.Context, owner, kind, raw string) (*url.URL, error) {
	target, err := canonicalEndpoint(kind, raw)
	if err != nil {
		return nil, err
	}
	if s.allowsPrivate(ctx, owner) {
		return target, nil
	}
	if kind == kindSMTP {
		if err := httpclient.CheckHost(target.Hostname()); err != nil {
			return nil, fmt.Errorf("%w: %w", pinagent.ErrInvalid, err)
		}
	} else {
		if err := httpclient.CheckEndpoint(target.String()); err != nil {
			return nil, fmt.Errorf("%w: %w", pinagent.ErrInvalid, err)
		}
		if target.Scheme != "https" {
			return nil, fmt.Errorf("%w: notification endpoint must use HTTPS", pinagent.ErrInvalid)
		}
	}
	return target, nil
}

func canonicalEndpoint(kind, raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	switch kind {
	case kindTelegram:
		if raw == "" {
			raw = telegramEndpoint
		}
	case kindResend:
		if raw == "" {
			raw = resendEndpoint
		}
	case kindSMTP:
		return canonicalSMTPEndpoint(raw)
	}
	target, err := url.Parse(raw)
	if err != nil || target.Hostname() == "" || target.User != nil || strings.Contains(raw, "#") ||
		(target.Scheme != "https" && target.Scheme != "http") {
		return nil, fmt.Errorf("%w: %w", pinagent.ErrInvalid, httpclient.ErrInvalidEndpoint)
	}

	host, port := strings.ToLower(target.Hostname()), target.Port()
	if target.Scheme == "https" && port == "443" || target.Scheme == "http" && port == "80" {
		port = ""
	}
	switch {
	case port != "":
		target.Host = net.JoinHostPort(host, port)
	case strings.Contains(host, ":"):
		target.Host = "[" + host + "]"
	default:
		target.Host = host
	}
	if target.EscapedPath() == "/" {
		target.Path = ""
	}
	return target, nil
}

func requireFreshSecret(previous, updated pinagent.NotificationChannel, secret *string) error {
	if previous.Secret == "" {
		return nil
	}
	endpoint, err := canonicalEndpoint(previous.Kind, previous.Endpoint)
	if err == nil && endpoint.String() == updated.Endpoint && previous.Kind == updated.Kind {
		return nil
	}
	if secret == nil || strings.TrimSpace(*secret) == "" || *secret == previous.Secret {
		return fmt.Errorf("%w: enter a fresh secret when changing a channel's endpoint or kind", pinagent.ErrInvalid)
	}
	return nil
}

func sameDeliveryConfig(a, b pinagent.NotificationChannel) bool {
	return a.Kind == b.Kind && a.Endpoint == b.Endpoint && a.Secret == b.Secret && a.Target == b.Target
}

func redactChannel(ch pinagent.NotificationChannel) pinagent.NotificationChannel {
	ch.HasSecret = ch.HasSecret || ch.Secret != ""
	ch.Secret = ""
	return ch
}

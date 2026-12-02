package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

// Routes registers the public, token-authenticated trigger endpoint.
func (s *Service) Routes(router gin.IRoutes) {
	router.POST(hookPath+":token", s.trigger)
}

func (s *Service) trigger(c *gin.Context) {
	writer := httpserver.UnwrapResponseWriter(c.Writer)
	body, err := io.ReadAll(http.MaxBytesReader(writer, c.Request.Body, MaxBodyBytes))
	if err != nil {
		if _, oversized := errors.AsType[*http.MaxBytesError](err); oversized {
			httpserver.WriteError(c.Writer, http.StatusRequestEntityTooLarge, "WEBHOOK_PAYLOAD_TOO_LARGE", "webhook payload is too large")
		} else {
			httpserver.WriteError(c.Writer, http.StatusBadRequest, "WEBHOOK_INVALID_PAYLOAD", "could not read webhook payload")
		}
		return
	}

	ctx, token, now := c.Request.Context(), c.Param("token"), s.now()
	hook, agent, err := s.triggerTarget(ctx, token)
	if err != nil {
		s.rejectTrigger(c, err)
		return
	}
	if !authenticated(hook, c.Request.Header, body, now) {
		s.rejectTrigger(c, pinagent.ErrUnauthorized)
		return
	}
	result, err := s.consume(ctx, hook, now)
	if err != nil {
		if errors.Is(err, pinagent.ErrExpired) && result.Destroyed {
			s.notifyDestroyed(ctx, result.Webhook, reasonExpired)
		}
		s.rejectTrigger(c, err)
		return
	}

	consumed := result.Webhook
	message := run.SystemMessage{
		Kind: "webhook", Title: consumed.Name, Source: "webhook", WebhookID: consumed.ID, WebhookName: consumed.Name,
		Method: c.Request.Method, Path: hookPath + token[:min(8, len(token))] + "...", ContentType: c.ContentType(),
		CallCount: consumed.CallCount, MaxCalls: consumed.MaxCalls,
	}
	payload := string(body)
	if len(body) == 0 {
		payload = "(empty payload)"
	}
	delivered, err := s.Submitter.SubmitSystem(ctx, consumed.OwnerID, agent.SessionID, payload, message, agent.RunOptions())
	if result.Destroyed {
		s.notifyDestroyed(ctx, consumed, reasonCallLimit)
	}
	if err != nil {
		s.logger().ErrorContext(ctx, "submit webhook payload", "webhook_id", consumed.ID, "error", err)
		httpserver.WriteError(c.Writer, http.StatusInternalServerError, "WEBHOOK_DELIVERY_FAILED", "could not deliver webhook")
		return
	}

	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusAccepted, gin.H{
		"accepted": true, "webhookId": consumed.ID, "runId": delivered.ID, "destroyed": result.Destroyed,
		"callCount": consumed.CallCount, "maxCalls": consumed.MaxCalls,
	})
}

func (s *Service) triggerTarget(ctx context.Context, token string) (pinagent.Webhook, pinagent.Agent, error) {
	hook, err := s.Webhooks.GetWebhookByTokenHash(ctx, pinagent.HashToken(token))
	if err != nil {
		return pinagent.Webhook{}, pinagent.Agent{}, err
	}
	agent, err := s.Agents.GetPinAgent(ctx, hook.OwnerID, hook.PinAgentID)
	if err != nil {
		return pinagent.Webhook{}, pinagent.Agent{}, err
	}
	if !agent.HasPlugin(run.PluginWebhook) {
		return pinagent.Webhook{}, pinagent.Agent{}, pinagent.ErrDisabled
	}
	return hook, agent, nil
}

func (s *Service) consume(ctx context.Context, hook pinagent.Webhook, now time.Time) (pinagent.WebhookConsumeResult, error) {
	release, err := s.mutations.Acquire(ctx, hook.ID, false)
	if err != nil {
		return pinagent.WebhookConsumeResult{}, err
	}
	defer release()
	return s.Webhooks.ConsumeWebhookCall(ctx, hook.TokenHash, now)
}

func (s *Service) rejectTrigger(c *gin.Context, err error) {
	switch {
	case errors.Is(err, pinagent.ErrNotFound):
		httpserver.WriteError(c.Writer, http.StatusNotFound, "WEBHOOK_NOT_FOUND", "webhook not found")
	case errors.Is(err, pinagent.ErrDisabled):
		httpserver.WriteError(c.Writer, http.StatusForbidden, "WEBHOOK_DISABLED", "webhook plugin is disabled")
	case errors.Is(err, pinagent.ErrUnauthorized):
		httpserver.WriteError(c.Writer, http.StatusUnauthorized, "WEBHOOK_UNAUTHORIZED", "invalid webhook credentials")
	case errors.Is(err, pinagent.ErrExpired):
		httpserver.WriteError(c.Writer, http.StatusGone, "WEBHOOK_EXPIRED", "webhook has expired")
	default:
		s.logger().ErrorContext(c.Request.Context(), "process webhook trigger", "error", err)
		httpserver.WriteError(c.Writer, http.StatusInternalServerError, "WEBHOOK_UNAVAILABLE", "webhook service is unavailable")
	}
}

func authenticated(hook pinagent.Webhook, headers http.Header, body []byte, now time.Time) bool {
	switch hook.SecretMode {
	case secretNone:
		return true
	case secretBearer:
		scheme, token, _ := strings.Cut(headers.Get("Authorization"), " ")
		return hook.Secret != "" && strings.EqualFold(scheme, "Bearer") &&
			subtle.ConstantTimeCompare([]byte(token), []byte(hook.Secret)) == 1
	case secretHMAC:
		return validSignature(headers, body, hook.Secret, now)
	default:
		return false
	}
}

func validSignature(headers http.Header, body []byte, secret string, now time.Time) bool {
	if secret == "" {
		return false
	}
	timestamp := headers.Get("X-Shinona-Timestamp")
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return false
	}
	const tolerance = 5 * time.Minute
	signedAt := time.Unix(seconds, 0)
	if signedAt.Before(now.Add(-tolerance)) || signedAt.After(now.Add(tolerance)) {
		return false
	}
	encoded, ok := strings.CutPrefix(headers.Get("X-Shinona-Signature"), "sha256=")
	if !ok || len(encoded) != hex.EncodedLen(sha256.Size) {
		return false
	}
	signature, err := hex.DecodeString(encoded)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = io.WriteString(mac, timestamp+".")
	_, _ = mac.Write(body)
	return hmac.Equal(signature, mac.Sum(nil))
}

package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
	"github.com/OXeu/shinona/internal/pinagent"
)

const (
	deliveryTimeout      = 15 * time.Second
	deliveryWriteTimeout = 5 * time.Second
	maxResponseBytes     = 64 << 10
	timestampHeader      = "X-Shinona-Timestamp"
	signatureHeader      = "X-Shinona-Signature"
)

var (
	publicClient  = httpclient.NoRedirectClient(&http.Client{Transport: httpclient.PublicTransport(deliveryTimeout, false)})
	privateClient = httpclient.NoRedirectClient(&http.Client{Transport: httpclient.DirectTransport(deliveryTimeout)})
)

type deliveryMessage struct {
	Event      string    `json:"event"`
	Severity   string    `json:"severity"`
	Title      string    `json:"title"`
	Body       string    `json:"body"`
	Source     string    `json:"source"`
	SessionURL string    `json:"sessionUrl"`
	CreatedAt  time.Time `json:"createdAt"`
}

type deliveryResult struct {
	channel pinagent.NotificationChannel
	sentAt  time.Time
	err     error
}

func (s *Service) deliver(ctx context.Context, ch pinagent.NotificationChannel, message deliveryMessage) deliveryResult {
	var err error
	if ch.Kind == kindSMTP {
		err = s.sendSMTP(ctx, ch, message)
	} else {
		err = s.post(ctx, ch, message)
	}
	return deliveryResult{channel: ch, sentAt: s.now(), err: err}
}

func (s *Service) post(ctx context.Context, ch pinagent.NotificationChannel, message deliveryMessage) error {
	target, err := s.endpointURL(ctx, ch.OwnerID, ch.Kind, ch.Endpoint)
	if err != nil {
		return err
	}
	switch ch.Kind {
	case kindTelegram:
		if !validTelegramToken(ch.Secret) {
			return fmt.Errorf("%w: invalid Telegram bot token", pinagent.ErrInvalid)
		}
		target = target.JoinPath("bot"+ch.Secret, "sendMessage")
	case kindResend:
		if err := validateEmailSecret(ch.Kind, ch.Secret); err != nil {
			return err
		}
		target = target.JoinPath("emails")
	}
	timestamp := strconv.FormatInt(s.now().Unix(), 10)
	body, err := notificationPayload(ch, message, timestamp)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(body))
	if err != nil {
		return errors.New("could not construct notification request")
	}
	req.Header.Set("Content-Type", "application/json")
	switch {
	case ch.Kind == kindWebhook && ch.Secret != "":
		signWebhook(req, ch.Secret, timestamp, body)
	case ch.Kind == kindResend:
		req.Header.Set("Authorization", "Bearer "+ch.Secret)
	}

	response, err := s.deliveryHTTPClient(ctx, ch.OwnerID).Do(req)
	if err != nil {
		return safeDeliveryError(ctx, err)
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("notification endpoint returned HTTP %d", response.StatusCode)
	}
	data, exceeded, err := httpclient.ReadBounded(response.Body, maxResponseBytes)
	if err != nil {
		return safeDeliveryError(ctx, err)
	}
	if exceeded {
		return errors.New("notification response exceeds size limit")
	}
	return checkProviderResponse(ch.Kind, data)
}

func (s *Service) deliveryHTTPClient(ctx context.Context, owner string) *http.Client {
	if s.allowsPrivate(ctx, owner) {
		return privateClient
	}
	return publicClient
}

func safeDeliveryError(ctx context.Context, err error) error {
	// HTTP errors can contain credential-bearing webhook URLs or Telegram tokens.
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, httpclient.ErrPrivateEndpoint) {
		return httpclient.ErrPrivateEndpoint
	}
	return errors.New("notification endpoint request failed")
}

func notificationPayload(ch pinagent.NotificationChannel, message deliveryMessage, timestamp string) ([]byte, error) {
	text := formatMessage(message)
	var payload any
	switch ch.Kind {
	case kindWebhook:
		payload = message
	case kindFeishu:
		payload = feishuPayload(text, timestamp, ch.Secret)
	case kindTelegram:
		payload = map[string]string{"chat_id": ch.Target, "text": text}
	case kindSlack:
		payload = map[string]string{"text": text}
	case kindDiscord:
		payload = map[string]string{"content": text}
	case kindResend:
		var err error
		payload, err = resendPayload(ch.Target, message.Title, text)
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("%w: unknown notification channel kind", pinagent.ErrInvalid)
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, errors.New("could not encode notification payload")
	}
	return data, nil
}

func formatMessage(message deliveryMessage) string {
	text := "[" + strings.ToUpper(message.Severity) + "] " + message.Title
	if message.Body != "" {
		text += "\n" + message.Body
	}
	if message.SessionURL != "" {
		text += "\n" + message.SessionURL
	}
	return text
}

func signWebhook(req *http.Request, secret, timestamp string, body []byte) {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = io.WriteString(mac, timestamp+".")
	_, _ = mac.Write(body)
	req.Header.Set(timestampHeader, timestamp)
	req.Header.Set(signatureHeader, hex.EncodeToString(mac.Sum(nil)))
}

func feishuPayload(text, timestamp, secret string) any {
	payload := struct {
		Type      string            `json:"msg_type"`
		Content   map[string]string `json:"content"`
		Timestamp string            `json:"timestamp,omitempty"`
		Sign      string            `json:"sign,omitempty"`
	}{Type: "text", Content: map[string]string{"text": text}}
	if secret != "" {
		mac := hmac.New(sha256.New, []byte(timestamp+"\n"+secret))
		payload.Timestamp = timestamp
		payload.Sign = base64.StdEncoding.EncodeToString(mac.Sum(nil))
	}
	return payload
}

func checkProviderResponse(kind string, data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	switch kind {
	case kindTelegram:
		var result struct {
			OK bool `json:"ok"`
		}
		if err := json.Unmarshal(data, &result); err != nil || !result.OK {
			return errors.New("notification rejected by Telegram")
		}
	case kindFeishu:
		var result struct {
			Code       *int `json:"code"`
			StatusCode *int `json:"StatusCode"`
		}
		err := json.Unmarshal(data, &result)
		if err != nil || (result.Code == nil && result.StatusCode == nil) {
			return errors.New("invalid notification response from Feishu")
		}
		if (result.Code != nil && *result.Code != 0) || (result.StatusCode != nil && *result.StatusCode != 0) {
			return errors.New("notification rejected by Feishu")
		}
	}
	return nil
}

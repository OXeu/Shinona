package notify

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/OXeu/shinona/internal/pinagent"
)

type WebPushStatus struct {
	Enabled       bool                           `json:"enabled"`
	PublicKey     string                         `json:"publicKey"`
	Subscriptions []pinagent.WebPushSubscription `json:"subscriptions"`
}

type SubscribeWebPushInput struct {
	Endpoint  string `json:"endpoint"`
	P256DH    string `json:"p256dh"`
	Auth      string `json:"auth"`
	UserAgent string `json:"userAgent"`
}

func (s *Service) WebPushPublicKey() string {
	return s.VAPIDPublicKey
}

func (s *Service) webPushEnabled() bool {
	return s.WebPush != nil && s.WebPushPublicKey() != ""
}

func (s *Service) WebPushStatus(ctx context.Context, owner string) (WebPushStatus, error) {
	status := WebPushStatus{Enabled: s.webPushEnabled(), PublicKey: s.WebPushPublicKey(), Subscriptions: []pinagent.WebPushSubscription{}}
	if s.WebPush != nil {
		subscriptions, err := s.WebPush.ListWebPushSubscriptions(ctx, owner)
		if err != nil {
			return WebPushStatus{}, err
		}
		if len(subscriptions) > 0 {
			status.Subscriptions = subscriptions
		}
	}
	return status, nil
}

func (s *Service) SubscribeWebPush(ctx context.Context, owner string, input SubscribeWebPushInput) (pinagent.WebPushSubscription, error) {
	if s.WebPush == nil {
		return pinagent.WebPushSubscription{}, pinagent.ErrDisabled
	}
	if owner == "" {
		return pinagent.WebPushSubscription{}, fmt.Errorf("%w: owner is required", pinagent.ErrInvalid)
	}
	endpoint, err := s.endpointURL(ctx, owner, "", input.Endpoint)
	if err != nil {
		return pinagent.WebPushSubscription{}, err
	}
	publicKey, authSecret, err := subscriptionKeys(input.P256DH, input.Auth)
	if err != nil {
		return pinagent.WebPushSubscription{}, err
	}
	if _, err := ecdh.P256().NewPublicKey(publicKey); err != nil {
		return pinagent.WebPushSubscription{}, fmt.Errorf("%w: invalid Web Push p256dh public key", pinagent.ErrInvalid)
	}
	if !utf8.ValidString(input.UserAgent) || utf8.RuneCountInString(input.UserAgent) > 240 {
		return pinagent.WebPushSubscription{}, fmt.Errorf("%w: Web Push user agent must contain at most 240 characters", pinagent.ErrInvalid)
	}
	return s.WebPush.UpsertWebPushSubscription(ctx, pinagent.WebPushSubscription{
		ID: uuid.New().String(), OwnerID: owner, Endpoint: endpoint.String(),
		P256DH: base64.RawURLEncoding.EncodeToString(publicKey), Auth: base64.RawURLEncoding.EncodeToString(authSecret),
		UserAgent: input.UserAgent,
	})
}

func (s *Service) UnsubscribeWebPush(ctx context.Context, owner, endpoint string) error {
	if s.WebPush == nil {
		return pinagent.ErrDisabled
	}
	target, err := canonicalEndpoint("", endpoint)
	if err != nil {
		return err
	}
	return s.WebPush.DeleteWebPushSubscription(ctx, owner, target.String())
}

func (s *Service) DeleteWebPushSubscription(ctx context.Context, owner, id string) error {
	if s.WebPush == nil {
		return pinagent.ErrDisabled
	}
	return s.WebPush.DeleteWebPushSubscriptionByID(ctx, owner, id)
}

func (s *Service) TestWebPush(ctx context.Context, owner string) error {
	if !s.webPushEnabled() {
		return pinagent.ErrDisabled
	}
	subscriptions, err := s.WebPush.ListWebPushSubscriptions(ctx, owner)
	if err != nil {
		return err
	}
	if len(subscriptions) == 0 {
		return fmt.Errorf("%w: no Web Push subscriptions", pinagent.ErrNotFound)
	}
	deliveryCtx, stopDelivery := context.WithTimeout(ctx, deliveryTimeout)
	defer stopDelivery()
	results := s.deliverWebPush(deliveryCtx, subscriptions, webPushMessage{
		Title: "Shinona test notification", Body: "This browser can receive notifications.", Severity: severityInfo,
	})
	writeCtx, stopWrite := context.WithTimeout(context.WithoutCancel(ctx), deliveryWriteTimeout)
	defer stopWrite()
	for _, result := range results {
		err = errors.Join(err, result.err, s.recordWebPushDelivery(writeCtx, owner, result))
	}
	return errors.Join(err, deliveryCtx.Err())
}

type webPushMessage struct {
	Title          string `json:"title"`
	Body           string `json:"body"`
	Severity       string `json:"severity"`
	URL            string `json:"url"`
	NotificationID string `json:"notificationId"`
}

type webPushResult struct {
	id     string
	sentAt time.Time
	status int
	err    error
}

func (s *Service) deliverWebPush(
	ctx context.Context, subscriptions []pinagent.WebPushSubscription, message webPushMessage,
) []webPushResult {
	if len(subscriptions) == 0 {
		return nil
	}
	payload, encodeErr := webPushPayload(message)
	results := make([]webPushResult, 0, len(subscriptions))
	for _, subscription := range subscriptions {
		if ctx.Err() != nil {
			break
		}
		result := webPushResult{id: subscription.ID, err: encodeErr}
		if encodeErr == nil {
			result.status, result.err = s.postWebPush(ctx, subscription, payload)
		}
		result.sentAt = s.now()
		results = append(results, result)
	}
	return results
}

func webPushPayload(message webPushMessage) ([]byte, error) {
	// Trim only the body, preserving the title and navigation metadata for the browser.
	body := message.Body
	message.Body = webPushBodyPrefix(body, min(len(body), maxWebPushPlaintext))
	data, err := json.Marshal(message)
	if err != nil || len(data) <= maxWebPushPlaintext {
		return data, err
	}

	// Escaping can make the JSON longer than the original UTF-8 bytes.
	var best []byte
	for low, high := 0, len(message.Body)-1; low <= high; {
		mid := low + (high-low)/2
		message.Body = webPushBodyPrefix(body, mid)
		data, err := json.Marshal(message)
		if err != nil {
			return nil, err
		}
		if len(data) > maxWebPushPlaintext {
			high = mid - 1
		} else {
			best = data
			low = mid + 1
		}
	}
	if best == nil {
		return nil, errWebPushPayloadSize
	}
	return best, nil
}

func webPushBodyPrefix(body string, end int) string {
	for end > 0 && end < len(body) && !utf8.RuneStart(body[end]) {
		end--
	}
	return body[:end]
}

func (s *Service) postWebPush(ctx context.Context, subscription pinagent.WebPushSubscription, plaintext []byte) (int, error) {
	endpoint, err := s.endpointURL(ctx, subscription.OwnerID, "", subscription.Endpoint)
	if err != nil {
		return 0, err
	}
	publicKey, authSecret, err := subscriptionKeys(subscription.P256DH, subscription.Auth)
	if err != nil {
		return 0, err
	}
	encrypted, err := encryptWebPushPayload(plaintext, publicKey, authSecret)
	if err != nil {
		return 0, err
	}
	subject := cmp.Or(strings.TrimSpace(s.VAPIDSubject), "mailto:shinona@localhost")
	authorization, err := vapidAuthorization(endpoint, s.VAPIDPublicKey, s.VAPIDPrivateKey, subject, s.now())
	if err != nil {
		return 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(encrypted))
	if err != nil {
		return 0, errors.New("could not construct Web Push request")
	}
	request.Header.Set("Authorization", authorization)
	request.Header.Set("Content-Encoding", "aes128gcm")
	request.Header.Set("Content-Type", "application/octet-stream")
	request.Header.Set("TTL", "86400")
	response, err := s.deliveryHTTPClient(ctx, subscription.OwnerID).Do(request)
	if err != nil {
		return 0, safeDeliveryError(ctx, err)
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return response.StatusCode, fmt.Errorf("web push endpoint returned HTTP %d", response.StatusCode)
	}
	return response.StatusCode, nil
}

func subscriptionKeys(p256dh, auth string) (publicKey, authSecret []byte, err error) {
	publicKey, err = decodeWebPushKey(p256dh, webPushPublicSize)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: invalid base64url Web Push p256dh public key", pinagent.ErrInvalid)
	}
	authSecret, err = decodeWebPushKey(auth, webPushAuthSize)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: Web Push auth must be a 16-byte base64url secret", pinagent.ErrInvalid)
	}
	return publicKey, authSecret, nil
}

func (s *Service) recordWebPushDelivery(ctx context.Context, owner string, result webPushResult) error {
	var err error
	switch {
	case result.status == http.StatusNotFound || result.status == http.StatusGone:
		err = s.WebPush.DeleteWebPushSubscriptionByID(ctx, owner, result.id)
	case result.err == nil:
		err = s.WebPush.TouchWebPushSubscription(ctx, owner, result.id, result.sentAt)
	}
	if errors.Is(err, pinagent.ErrNotFound) {
		// The owner may have unsubscribed while the request was in flight.
		return nil
	}
	return err
}

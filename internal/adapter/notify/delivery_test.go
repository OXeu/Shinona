package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
	"github.com/OXeu/shinona/internal/pinagent"
)

func TestDeliveryPayloads(t *testing.T) {
	s, _ := testService(t)
	s.AllowPrivateEndpoints = true
	now := time.Unix(1_750_000_000, 0).UTC()
	s.Now = func() time.Time { return now }
	message := deliveryMessage{
		Event: "notification", Severity: severityWarn, Title: "Attention", Body: "Please review",
		Source: "system", SessionURL: "https://shinona.example.test/sessions/abc", CreatedAt: now,
	}
	const formatted = "[WARN] Attention\nPlease review\nhttps://shinona.example.test/sessions/abc"
	for _, tc := range []struct {
		kind, path, secret, target, response string
		check                                func(*testing.T, *http.Request, []byte)
	}{
		{kindWebhook, "/hook", "signing-key", "", "", func(t *testing.T, r *http.Request, data []byte) {
			var got deliveryMessage
			if err := json.Unmarshal(data, &got, json.RejectUnknownMembers(true)); err != nil || got != message {
				t.Errorf("webhook payload = %+v, %v", got, err)
			}
			const timestamp = "1750000000"
			mac := hmac.New(sha256.New, []byte("signing-key"))
			_, _ = mac.Write(append([]byte(timestamp+"."), data...))
			if r.Header.Get("X-Shinona-Timestamp") != timestamp ||
				r.Header.Get("X-Shinona-Signature") != hex.EncodeToString(mac.Sum(nil)) {
				t.Error("invalid webhook signature")
			}
		}},
		{kindFeishu, "/hook", "feishu-key", "", `{"code":0}`, func(t *testing.T, _ *http.Request, data []byte) {
			var got struct {
				Type      string            `json:"msg_type"`
				Content   map[string]string `json:"content"`
				Timestamp string            `json:"timestamp"`
				Sign      string            `json:"sign"`
			}
			if err := json.Unmarshal(data, &got); err != nil {
				t.Errorf("invalid Feishu JSON: %v", err)
				return
			}
			const timestamp = "1750000000"
			mac := hmac.New(sha256.New, []byte(timestamp+"\nfeishu-key"))
			if got.Type != "text" || got.Content["text"] != formatted ||
				got.Timestamp != timestamp || got.Sign != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
				t.Errorf("invalid Feishu payload: %+v", got)
			}
		}},
		{kindTelegram, "/hook/bot123:token/sendMessage", "123:token", "-100123", `{"ok":true}`,
			checkTextPayload(map[string]string{"chat_id": "-100123", "text": formatted})},
		{kindSlack, "/hook", "", "", "ok", checkTextPayload(map[string]string{"text": formatted})},
		{kindDiscord, "/hook", "", "", "", checkTextPayload(map[string]string{"content": formatted})},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			var received atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				received.Add(1)
				if r.Method != http.MethodPost || r.URL.Path != tc.path || r.Header.Get("Content-Type") != "application/json" {
					t.Errorf("unexpected request %s %s with Content-Type %q", r.Method, r.URL.Path, r.Header.Get("Content-Type"))
				}
				data, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				tc.check(t, r, data)
				_, _ = io.WriteString(w, tc.response)
			}))
			defer server.Close()
			ctx := t.Context()
			ch, err := s.CreateChannel(ctx, testOwner, CreateChannelInput{
				Name: tc.kind, Kind: tc.kind, Endpoint: server.URL + "/hook",
				Secret: tc.secret, Target: tc.target, Enabled: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			n, err := s.Dispatch(ctx, testOwner, DispatchInput{
				Title: message.Title, Severity: message.Severity, Body: message.Body,
				SessionURL: message.SessionURL, ChannelNames: []string{ch.Name},
			})
			if err != nil || n.DeliveryStatus != statusSent || received.Load() != 1 {
				t.Fatalf("delivery status = %s, requests = %d, error = %v", n.DeliveryStatus, received.Load(), err)
			}
		})
	}
}

func checkTextPayload(want map[string]string) func(*testing.T, *http.Request, []byte) {
	return func(t *testing.T, r *http.Request, data []byte) {
		t.Helper()
		var got map[string]string
		err := json.Unmarshal(data, &got)
		if err != nil || len(got) != len(want) {
			t.Errorf("payload = %v, %v", got, err)
		}
		for key, value := range want {
			if got[key] != value {
				t.Errorf("field %q = %q, want %q", key, got[key], value)
			}
		}
		if r.Header.Get("X-Shinona-Signature") != "" || r.Header.Get("X-Shinona-Timestamp") != "" {
			t.Error("unexpected webhook signature")
		}
	}
}

func TestPublicEndpointPolicy(t *testing.T) {
	s, store := testService(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("private endpoint received an outbound request")
	}))
	defer server.Close()
	ctx := t.Context()
	for _, endpoint := range []string{
		server.URL, "https://localhost./hook", "https://[::1]/hook", "https://169.254.169.254/",
		"http://example.test/hook", "https://person:password@example.test/hook",
	} {
		_, err := s.CreateChannel(ctx, testOwner, CreateChannelInput{Name: "unsafe", Kind: kindWebhook, Endpoint: endpoint})
		if !errors.Is(err, pinagent.ErrInvalid) || strings.Contains(err.Error(), "password") {
			t.Errorf("invalid endpoint yielded %v", err)
		}
	}
	// Previously stored endpoints are subject to the same policy at send time.
	ch, err := store.CreateNotificationChannel(ctx, pinagent.NotificationChannel{
		ID: "legacy", OwnerID: testOwner, Name: "legacy", Kind: kindWebhook, Endpoint: server.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	ch, err = s.TestChannel(ctx, testOwner, ch.ID)
	if !errors.Is(err, httpclient.ErrPrivateEndpoint) || ch.LastError == "" || ch.LastSentAt != nil {
		t.Fatalf("sending to private endpoint = %+v, %v", ch, err)
	}
}

func TestTestChannelDeliveryUpdatesAndSafety(t *testing.T) {
	s, _ := testService(t)
	s.AllowPrivateEndpoints = true
	ctx := t.Context()
	const endpointToken = "private-endpoint-token"
	const botToken = "123:private-bot-token"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/redirect/"):
			http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
		case strings.HasPrefix(r.URL.Path, "/huge/"):
			_, _ = io.WriteString(w, strings.Repeat("x", maxResponseBytes+1))
		case strings.HasPrefix(r.URL.Path, "/reject/"):
			_, _ = io.WriteString(w, `{"ok":false,"description":"`+botToken+`"}`)
		case strings.HasPrefix(r.URL.Path, "/feishu/"):
			_, _ = io.WriteString(w, `{"code":19021,"msg":"`+endpointToken+`"}`)
		case r.URL.Path == "/target":
			t.Error("notification sender followed a redirect")
		default:
			var payload deliveryMessage
			if err := json.UnmarshalRead(r.Body, &payload); err != nil || payload.Event != "notification.test" ||
				payload.Title != "Shinona test notification" {
				t.Errorf("test message = %+v, %v", payload, err)
			}
		}
	}))
	defer server.Close()

	ch := createTestChannel(t, s, "disabled test", server.URL, false)
	sent, err := s.TestChannel(ctx, testOwner, ch.ID)
	if err != nil || sent.LastSentAt == nil || sent.LastError != "" {
		t.Fatalf("test send state = %+v, %v", sent, err)
	}

	for _, tc := range []struct{ path, kind, expected string }{
		{"/redirect/", kindWebhook, "HTTP 307"},
		{"/huge/", kindWebhook, "size limit"},
		{"/reject/", kindTelegram, "rejected by Telegram"},
		{"/feishu/", kindFeishu, "rejected by Feishu"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			ch, err := s.CreateChannel(ctx, testOwner, CreateChannelInput{
				Name: tc.path, Kind: tc.kind, Endpoint: server.URL + tc.path + endpointToken, Secret: botToken, Target: "1",
			})
			if err != nil {
				t.Fatal(err)
			}
			saved, err := s.TestChannel(ctx, testOwner, ch.ID)
			if err == nil || !strings.Contains(err.Error(), tc.expected) || saved.LastError != err.Error() || saved.LastSentAt != nil {
				t.Fatalf("test failure state = %+v, %v", saved, err)
			}
			if strings.Contains(saved.LastError, endpointToken) || strings.Contains(saved.LastError, botToken) {
				t.Fatal("delivery error exposed endpoint credentials")
			}
		})
	}
}

func TestDispatchRecordsCanceledDelivery(t *testing.T) {
	s, _ := testService(t)
	s.AllowPrivateEndpoints = true
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		cancel()
		<-r.Context().Done()
	}))
	defer server.Close()
	ch := createTestChannel(t, s, "canceled", server.URL, true)

	n, err := s.Dispatch(ctx, testOwner, DispatchInput{Title: "Canceled delivery", External: true})
	if err != nil || n.DeliveryStatus != statusFailed {
		t.Fatalf("canceled dispatch state = %+v, %v", n, err)
	}
	entries, err := s.ListNotifications(t.Context(), testOwner, false, 1)
	if err != nil || len(entries) != 1 || entries[0].ID != n.ID || entries[0].DeliveryStatus != statusFailed {
		t.Fatalf("saved canceled dispatch = %+v, %v", entries, err)
	}
	ch, err = s.GetChannel(t.Context(), testOwner, ch.ID)
	if err != nil || ch.LastError != context.Canceled.Error() || ch.LastSentAt != nil {
		t.Fatalf("canceled channel state = %+v, %v", ch, err)
	}
}

func TestWebhookPrivateEndpointsForOwner(t *testing.T) {
	s, _ := testService(t)
	s.AllowPrivateForOwner = func(_ context.Context, owner string) bool { return owner == testOwner }
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	ctx := t.Context()
	input := CreateChannelInput{Name: "Private webhook", Kind: kindWebhook, Endpoint: server.URL, Enabled: true}
	ch, err := s.CreateChannel(ctx, testOwner, input)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.post(ctx, ch, deliveryMessage{Title: "Test"}); err != nil {
		t.Fatalf("allowed delivery: %v", err)
	}
	if _, err := s.CreateChannel(ctx, otherOwner, input); !errors.Is(err, httpclient.ErrPrivateEndpoint) {
		t.Fatalf("disallowed creation: %v", err)
	}
	ch.OwnerID = otherOwner
	if err := s.post(ctx, ch, deliveryMessage{Title: "Test"}); !errors.Is(err, httpclient.ErrPrivateEndpoint) {
		t.Fatalf("disallowed delivery: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("received %d deliveries, want 1", hits.Load())
	}
}

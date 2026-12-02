package notify

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json/v2"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
	"github.com/OXeu/shinona/internal/pinagent"
)

func testWebPushService(t *testing.T) *Service {
	t.Helper()
	s, store := testService(t)
	s.WebPush = store
	publicKey, privateKey, err := GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	s.VAPIDPublicKey, s.VAPIDPrivateKey = publicKey, privateKey
	return s
}

func testWebPushKeys(t *testing.T) (SubscribeWebPushInput, *ecdh.PrivateKey, []byte) {
	t.Helper()
	subscriber, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	authSecret := make([]byte, 16)
	_, _ = rand.Read(authSecret)
	return SubscribeWebPushInput{
		P256DH: base64.RawURLEncoding.EncodeToString(subscriber.PublicKey().Bytes()),
		Auth:   base64.RawURLEncoding.EncodeToString(authSecret), UserAgent: "Browser test fixture",
	}, subscriber, authSecret
}

func TestWebPushSubscriptionLifecycle(t *testing.T) {
	s := testWebPushService(t)
	ctx := t.Context()
	info, err := (&Service{}).WebPushStatus(ctx, testOwner)
	if err != nil || info.Enabled || info.PublicKey != "" || info.Subscriptions == nil {
		t.Fatalf("disabled Web Push status = %+v, %v", info, err)
	}
	input, _, _ := testWebPushKeys(t)
	input.Endpoint = "https://PUSH.example.test:443/subscriber?q=opaque"
	input.UserAgent = strings.Repeat("界", 240)
	first, err := s.SubscribeWebPush(ctx, testOwner, input)
	if err != nil || first.ID == "" || first.Endpoint != "https://push.example.test/subscriber?q=opaque" {
		t.Fatalf("subscribe = %+v, %v", first, err)
	}
	updated, _, _ := testWebPushKeys(t)
	updated.Endpoint, updated.UserAgent = first.Endpoint, "refreshed"
	second, err := s.SubscribeWebPush(ctx, testOwner, updated)
	if err != nil || second.ID != first.ID || second.Auth != updated.Auth || second.UserAgent != updated.UserAgent {
		t.Fatalf("subscription refresh = %+v, %v", second, err)
	}
	info, err = s.WebPushStatus(ctx, testOwner)
	if err != nil || !info.Enabled || info.PublicKey != s.WebPushPublicKey() || len(info.Subscriptions) != 1 {
		t.Fatalf("owner Web Push status = %+v, %v", info, err)
	}
	raw, err := json.Marshal(info)
	if err != nil || bytes.Contains(raw, []byte(updated.Auth)) || bytes.Contains(raw, []byte(updated.P256DH)) {
		t.Fatal("subscription status JSON exposed key material")
	}
	if err := s.DeleteWebPushSubscription(ctx, otherOwner, second.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("cross-owner deletion yielded %v", err)
	}
	if err := s.UnsubscribeWebPush(ctx, otherOwner, input.Endpoint); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("cross-owner unsubscribe yielded %v", err)
	}
	if err := s.UnsubscribeWebPush(ctx, testOwner, input.Endpoint); err != nil {
		t.Fatal(err)
	}
	info, err = s.WebPushStatus(ctx, testOwner)
	if err != nil || len(info.Subscriptions) != 0 {
		t.Fatalf("unsubscribed Web Push status = %+v, %v", info, err)
	}
}

func TestWebPushSubscriptionValidation(t *testing.T) {
	s := testWebPushService(t)
	input, _, _ := testWebPushKeys(t)
	input.Endpoint = "https://push.example.test/subscriber"
	for _, invalid := range []SubscribeWebPushInput{
		{Endpoint: "http://push.example.test", P256DH: input.P256DH, Auth: input.Auth},
		{Endpoint: "https://user:pass@push.example.test", P256DH: input.P256DH, Auth: input.Auth},
		{Endpoint: input.Endpoint, P256DH: input.P256DH, Auth: "bad!"},
		{Endpoint: input.Endpoint, P256DH: input.P256DH, Auth: base64.RawURLEncoding.EncodeToString(make([]byte, 15))},
		{Endpoint: input.Endpoint, P256DH: input.P256DH, Auth: input.Auth, UserAgent: strings.Repeat("界", 241)},
		{Endpoint: input.Endpoint, P256DH: base64.RawURLEncoding.EncodeToString(make([]byte, 65)), Auth: input.Auth},
		{Endpoint: input.Endpoint, P256DH: "BA", Auth: input.Auth},
	} {
		if _, err := s.SubscribeWebPush(t.Context(), testOwner, invalid); !errors.Is(err, pinagent.ErrInvalid) {
			t.Errorf("invalid subscription yielded %v", err)
		}
	}
	for _, endpoint := range []string{"https://127.0.0.1:8080/push", "https://[::1]/push", "https://localhost./push"} {
		input.Endpoint = endpoint
		if _, err := s.SubscribeWebPush(t.Context(), testOwner, input); !errors.Is(err, httpclient.ErrPrivateEndpoint) {
			t.Errorf("private push endpoint %q yielded %v", endpoint, err)
		}
	}
}

func TestDispatchWebPushPayloadAndPreferences(t *testing.T) {
	s := testWebPushService(t)
	s.AllowPrivateEndpoints = true
	now := time.Date(2026, 6, 1, 23, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	input, subscriber, authSecret := testWebPushKeys(t)
	requests := make(chan []byte, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/device?token=opaque" ||
			r.Header.Get("Content-Encoding") != "aes128gcm" || r.Header.Get("Content-Type") != "application/octet-stream" ||
			r.Header.Get("TTL") != "86400" {
			t.Errorf("unexpected Web Push request: %s %s, headers %v", r.Method, r.URL, r.Header)
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		requests <- data
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	input.Endpoint = server.URL + "/device?token=opaque"
	for _, owner := range []string{testOwner, otherOwner} {
		if _, err := s.SubscribeWebPush(t.Context(), owner, input); err != nil {
			t.Fatal(err)
		}
	}
	prefs := pinagent.NotificationPreferences{
		QuietHoursEnabled: true, QuietStart: "22:00", QuietEnd: "08:00", Timezone: "UTC", MinExternalSeverity: severityWarn,
	}
	if _, err := s.SavePreferences(t.Context(), testOwner, prefs); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		hour     int
		severity string
		silenced bool
		external bool
		status   string
	}{
		{23, severityWarn, false, true, statusQuietHours},
		{23, severityUrgent, true, true, statusSilenced},
		{8, severityInfo, false, true, statusInAppOnly},
		{8, severityWarn, false, false, statusInAppOnly},
		{23, severityUrgent, false, true, statusSent},
	} {
		now = time.Date(2026, 6, 1, tc.hour, 0, 0, 0, time.UTC)
		const title, body, link = "Report", "Ready ☀\nand waiting", "/sessions/fixture"
		n, err := s.Dispatch(t.Context(), testOwner, DispatchInput{
			Title: title, Body: body, SessionURL: link, Severity: tc.severity, External: tc.external, Silenced: tc.silenced,
		})
		if err != nil || n.DeliveryStatus != tc.status {
			t.Fatalf("Web Push Dispatch status = %q, want %q, error = %v", n.DeliveryStatus, tc.status, err)
		}
		if tc.status != statusSent {
			if len(requests) != 0 {
				t.Fatal("suppressed notification reached a push endpoint")
			}
			continue
		}
		if len(requests) != 1 {
			t.Fatalf("expected one owner-scoped push request, got %d", len(requests))
		}
		plaintext := decryptWebPush(t, <-requests, subscriber, authSecret)
		want := `{"title":"Report","body":"Ready ☀\nand waiting","severity":"urgent","url":"/sessions/fixture","notificationId":"` + n.ID + `"}`
		if string(plaintext) != want {
			t.Fatalf("decrypted push payload = %s, want %s", plaintext, want)
		}
	}
	status, err := s.WebPushStatus(t.Context(), testOwner)
	if err != nil || len(status.Subscriptions) != 1 || status.Subscriptions[0].LastUsedAt == nil ||
		!status.Subscriptions[0].LastUsedAt.Equal(now) {
		t.Fatalf("successful push usage status = %+v, %v", status, err)
	}
}

func TestWebPushVAPIDES256(t *testing.T) {
	s := testWebPushService(t)
	s.AllowPrivateEndpoints = true
	now := time.Date(2026, 6, 1, 23, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	requests := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Header.Get("Authorization")
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	input, _, _ := testWebPushKeys(t)
	input.Endpoint = server.URL + "/device?opaque=abc"
	if _, err := s.SubscribeWebPush(t.Context(), testOwner, input); err != nil {
		t.Fatal(err)
	}
	for _, subject := range []string{"", "https://shinona.example.test/contact"} {
		s.VAPIDSubject = subject
		if err := s.TestWebPush(t.Context(), testOwner); err != nil {
			t.Fatal(err)
		}
		if subject == "" {
			subject = "mailto:shinona@localhost"
		}
		verifyVAPID(t, <-requests, s.WebPushPublicKey(), server.URL, subject, now)
	}
}

func TestWebPushPrunesExpiredSubscriptions(t *testing.T) {
	s := testWebPushService(t)
	s.AllowPrivateEndpoints = true
	replies := map[string]int{"/gone": http.StatusGone, "/missing": http.StatusNotFound, "/retry": http.StatusServiceUnavailable}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(replies[r.URL.Path])
	}))
	defer server.Close()
	input, _, _ := testWebPushKeys(t)
	for endpoint := range replies {
		input.Endpoint = server.URL + endpoint
		if _, err := s.SubscribeWebPush(t.Context(), testOwner, input); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.Dispatch(t.Context(), testOwner, DispatchInput{Title: "Expired endpoint", External: true})
	if err != nil || n.DeliveryStatus != statusFailed {
		t.Fatalf("failed push Dispatch status = %q, error = %v", n.DeliveryStatus, err)
	}
	status, err := s.WebPushStatus(t.Context(), testOwner)
	if err != nil || len(status.Subscriptions) != 1 || status.Subscriptions[0].Endpoint != server.URL+"/retry" ||
		status.Subscriptions[0].LastUsedAt != nil {
		t.Fatalf("subscriptions after 410/404 = %+v, %v", status.Subscriptions, err)
	}
}

func TestDispatchWebPushAlongsideNamedChannel(t *testing.T) {
	s := testWebPushService(t)
	s.AllowPrivateEndpoints = true
	pushed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/push" {
			close(pushed)
			w.WriteHeader(http.StatusCreated)
			return
		}
		select {
		case <-pushed:
			w.WriteHeader(http.StatusNoContent)
		case <-time.After(5 * time.Second):
			t.Error("Web Push waited for the other channel to finish")
			w.WriteHeader(http.StatusGatewayTimeout)
		}
	}))
	defer server.Close()
	input, _, _ := testWebPushKeys(t)
	input.Endpoint = server.URL + "/push"
	if _, err := s.SubscribeWebPush(t.Context(), testOwner, input); err != nil {
		t.Fatal(err)
	}
	channel := createTestChannel(t, s, "primary", server.URL+"/webhook", true)
	n, err := s.Dispatch(t.Context(), testOwner, DispatchInput{Title: "Report", ChannelNames: []string{channel.Name}})
	if err != nil || n.DeliveryStatus != statusSent || len(n.Channels) != 1 || n.Channels[0] != channel.Name {
		t.Fatalf("combined dispatch = %+v, %v", n, err)
	}
}

func TestWebPushCompactsOversizedBody(t *testing.T) {
	body := strings.Repeat("☀\n", 1500)
	data, err := webPushPayload(webPushMessage{Title: "Report", Body: body, NotificationID: "test-id"})
	if err != nil || len(data) > maxWebPushPlaintext {
		t.Fatalf("compact push = %d bytes, %v", len(data), err)
	}
	var decoded webPushMessage
	if err := json.Unmarshal(data, &decoded); err != nil || decoded.Title != "Report" || decoded.NotificationID != "test-id" ||
		!strings.HasPrefix(body, decoded.Body) || decoded.Body == "" || decoded.Body == body || !utf8.ValidString(decoded.Body) {
		t.Fatalf("invalid compact push, body length = %d, error = %v", len(decoded.Body), err)
	}
}

func verifyVAPID(t *testing.T, authorization, publicKey, audience, subject string, now time.Time) {
	t.Helper()
	token, authKey, ok := strings.Cut(strings.TrimPrefix(authorization, "vapid t="), ", k=")
	if !strings.HasPrefix(authorization, "vapid t=") || !ok || authKey != publicKey {
		t.Fatalf("unexpected VAPID authorization = %q", authorization)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("JWT did not have three segments: %q", token)
	}
	decode := func(encoded string) []byte {
		result, err := base64.RawURLEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	var header map[string]string
	if err := json.Unmarshal(decode(parts[0]), &header); err != nil || header["typ"] != "JWT" || header["alg"] != "ES256" {
		t.Fatalf("JWT header = %+v, %v", header, err)
	}
	var claims struct {
		Aud string `json:"aud"`
		Sub string `json:"sub"`
		Exp int64  `json:"exp"`
	}
	if err := json.Unmarshal(decode(parts[1]), &claims); err != nil || claims.Aud != audience || claims.Sub != subject ||
		claims.Exp != now.Add(12*time.Hour).Unix() {
		t.Fatalf("JWT claims = %+v, %v", claims, err)
	}
	key, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), decode(publicKey))
	if err != nil {
		t.Fatal(err)
	}
	signature := decode(parts[2])
	hash := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(signature) != 64 || !ecdsa.Verify(key, hash[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) {
		t.Fatal("VAPID token did not have a valid raw ES256 signature")
	}
}

func decryptWebPush(t *testing.T, encrypted []byte, subscriber *ecdh.PrivateKey, authSecret []byte) []byte {
	t.Helper()
	if len(encrypted) < 103 || binary.BigEndian.Uint32(encrypted[16:20]) != 4096 || encrypted[20] != 65 {
		t.Fatal("invalid RFC 8188 record header")
	}
	salt, senderBytes, ciphertext := encrypted[:16], encrypted[21:86], encrypted[86:]
	sender, err := ecdh.P256().NewPublicKey(senderBytes)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := subscriber.ECDH(sender)
	if err != nil {
		t.Fatal(err)
	}
	derive := func(secret, salt []byte, info string, length int) []byte {
		derived, err := hkdf.Key(sha256.New, secret, salt, info, length)
		if err != nil {
			t.Fatal(err)
		}
		return derived
	}
	ikm := derive(shared, authSecret, "WebPush: info\x00"+string(subscriber.PublicKey().Bytes())+string(senderBytes), 32)
	key := derive(ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce := derive(ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil || len(plaintext) == 0 || plaintext[len(plaintext)-1] != 0x02 {
		t.Fatalf("Web Push decryption or final delimiter failed: %v", err)
	}
	return plaintext[:len(plaintext)-1]
}

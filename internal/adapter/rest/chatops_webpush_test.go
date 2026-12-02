package rest

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/OXeu/shinona/internal/adapter/chatops"
	"github.com/OXeu/shinona/internal/adapter/notify"
)

func TestChatOpsRESTLifecycle(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	agent := f.create(t, map[string]string{"name": "On call"}).PinAgent
	path := "/pin-agents/" + agent.ID + "/chatops"
	checkCode(t, f.request(t, "", http.MethodGet, path, nil, http.StatusUnauthorized), "AUTH_REQUIRED")
	checkCode(t, f.request(t, "bob", http.MethodGet, path, nil, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	empty := decode[chatOpsListResponse](t, f.request(t, "alice", http.MethodGet, path, nil, http.StatusOK))
	if empty.LongPollEnabled || empty.Channels == nil || len(empty.Channels) != 0 {
		t.Fatalf("empty ChatOps list = %+v", empty)
	}
	f.pins.ChatOps.EnableLongPoll = true

	const botToken, signingSecret = "telegram-bot-secret", "telegram-signing-secret"
	draft := map[string]any{
		"name": "Telegram", "provider": "telegram", "transportMode": "long_poll",
		"botToken": botToken, "signingSecret": signingSecret,
		"allowedUsers": []string{"123"}, "allowedChats": []string{"456"}, "adminUsers": []string{"789"},
	}
	checkCode(t, f.request(t, "bob", http.MethodPost, path, draft, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	response := f.request(t, "alice", http.MethodPost, path, draft, http.StatusCreated)
	issued := decode[chatops.IssuedChannel](t, response)
	ch := issued.Channel
	if ch.ID == "" || ch.PinAgentID != agent.ID || ch.Provider != "telegram" || ch.TransportMode != "long_poll" ||
		!ch.Enabled || ch.PermissionOverride != "READ_ONLY" || !ch.HasBotToken || !ch.HasSigningSecret ||
		!slices.Equal(ch.AllowedUsers, []string{"123"}) || !slices.Equal(ch.AllowedChats, []string{"456"}) ||
		!slices.Equal(ch.AdminUsers, []string{"789"}) || strings.Contains(response.Body.String(), botToken) ||
		strings.Contains(response.Body.String(), signingSecret) ||
		!strings.HasPrefix(issued.CallbackURL, pinWebhookOrigin+"/api/chatops/hooks/cho_") {
		t.Fatalf("created ChatOps channel = %s", response.Body)
	}
	checkChatOpsIsolation(t, f, path+"/"+ch.ID, ch.ID)

	itemPath := path + "/" + ch.ID
	response = f.request(t, "alice", http.MethodPatch, itemPath, map[string]any{
		"name": "Updated", "allowedChats": []string{}, "enabled": false, "clearSigningSecret": true, "permissionOverride": "WORKSPACE",
	}, http.StatusOK)
	patched := decode[chatOpsChannelResponse](t, response).Channel
	if patched.ID != ch.ID || patched.Name != "Updated" || patched.Provider != ch.Provider || patched.Enabled ||
		patched.PermissionOverride != "WORKSPACE" || patched.HasSigningSecret || !patched.HasBotToken ||
		patched.AllowedChats == nil || len(patched.AllowedChats) != 0 || !slices.Equal(patched.AllowedUsers, ch.AllowedUsers) {
		t.Fatalf("patched ChatOps channel = %s", response.Body)
	}
	rotated := decode[chatops.IssuedChannel](t, f.request(t, "alice", http.MethodPost, itemPath+"/rotate", nil, http.StatusOK))
	if rotated.Channel.ID != ch.ID || rotated.CallbackURL == issued.CallbackURL ||
		!strings.HasPrefix(rotated.CallbackURL, pinWebhookOrigin+"/api/chatops/hooks/cho_") {
		t.Fatalf("rotation did not issue a new callback URL for channel %s", ch.ID)
	}
	response = f.request(t, "alice", http.MethodGet, path, nil, http.StatusOK)
	list := decode[chatOpsListResponse](t, response)
	if !list.LongPollEnabled || len(list.Channels) != 1 || list.Channels[0].ID != ch.ID ||
		strings.Contains(response.Body.String(), botToken) || strings.Contains(response.Body.String(), rotated.CallbackURL) {
		t.Fatalf("ChatOps list = %s", response.Body)
	}
	f.request(t, "alice", http.MethodDelete, itemPath, nil, http.StatusNoContent)
	list = decode[chatOpsListResponse](t, f.request(t, "alice", http.MethodGet, path, nil, http.StatusOK))
	if list.Channels == nil || len(list.Channels) != 0 {
		t.Fatalf("ChatOps list after deletion = %+v", list)
	}
}

func checkChatOpsIsolation(t *testing.T, f pinAgentRESTFixture, itemPath, channelID string) {
	t.Helper()
	other := f.create(t, map[string]string{"name": "Other agent"}).PinAgent
	otherPath := "/pin-agents/" + other.ID + "/chatops/" + channelID
	for owner, path := range map[string]string{"bob": itemPath, "alice": otherPath} {
		checkCode(t, f.request(t, owner, http.MethodPatch, path, map[string]string{"name": "Changed"}, http.StatusNotFound),
			"PIN_AGENT_NOT_FOUND")
		checkCode(t, f.request(t, owner, http.MethodPost, path+"/rotate", nil, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
		checkCode(t, f.request(t, owner, http.MethodDelete, path, nil, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	}
}

func TestWebPushRESTLifecycle(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	const path = "/notifications/web-push"
	notifications := f.pins.Notifications
	checkCode(t, f.request(t, "", http.MethodGet, path, nil, http.StatusUnauthorized), "AUTH_REQUIRED")
	disabled := decode[notify.WebPushStatus](t, f.request(t, "alice", http.MethodGet, path, nil, http.StatusOK))
	if disabled.Enabled || disabled.PublicKey != "" || disabled.Subscriptions == nil || len(disabled.Subscriptions) != 0 {
		t.Fatalf("disabled Web Push status = %+v", disabled)
	}
	checkCode(t, f.request(t, "alice", http.MethodPost, path+"/test", nil, http.StatusForbidden), "PIN_AGENT_DISABLED")
	public, private, err := notify.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	notifications.VAPIDPublicKey, notifications.VAPIDPrivateKey = public, private

	push := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Encoding") != "aes128gcm" ||
			!strings.HasPrefix(r.Header.Get("Authorization"), "vapid t=") {
			http.Error(w, "unexpected Web Push request", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer push.Close()
	input := pushSubscriptionInput(t, push.URL+"/device")
	response := f.request(t, "alice", http.MethodPost, path+"/subscriptions", input, http.StatusCreated)
	subscription := decode[webPushSubscriptionResponse](t, response).Subscription
	if subscription.ID == "" || subscription.UserAgent != input.UserAgent || subscription.Endpoint != input.Endpoint ||
		strings.Contains(response.Body.String(), input.P256DH) || strings.Contains(response.Body.String(), input.Auth) {
		t.Fatalf("created Web Push subscription = %s", response.Body)
	}
	itemPath := path + "/subscriptions/" + subscription.ID
	unsubscribe := map[string]string{"endpoint": input.Endpoint}
	checkCode(t, f.request(t, "bob", http.MethodPost, path+"/unsubscribe", unsubscribe, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	checkCode(t, f.request(t, "bob", http.MethodDelete, itemPath, nil, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	checkCode(t, f.request(t, "bob", http.MethodPost, path+"/test", nil, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	checkWebPushStatus(t, f, "bob", public, "")

	f.request(t, "alice", http.MethodPost, path+"/test", nil, http.StatusNoContent)
	status := checkWebPushStatus(t, f, "alice", public, subscription.ID)
	if status.Subscriptions[0].LastUsedAt == nil {
		t.Fatal("test delivery did not update lastUsedAt")
	}
	f.request(t, "alice", http.MethodPost, path+"/unsubscribe", unsubscribe, http.StatusNoContent)
	checkWebPushStatus(t, f, "alice", public, "")

	response = f.request(t, "alice", http.MethodPost, path+"/subscriptions", input, http.StatusCreated)
	recreated := decode[webPushSubscriptionResponse](t, response).Subscription
	f.request(t, "alice", http.MethodDelete, path+"/subscriptions/"+recreated.ID, nil, http.StatusNoContent)
	checkWebPushStatus(t, f, "alice", public, "")
}

func pushSubscriptionInput(t *testing.T, endpoint string) notify.SubscribeWebPushInput {
	t.Helper()
	key, _, err := notify.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	return notify.SubscribeWebPushInput{
		Endpoint: endpoint, P256DH: key, Auth: base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef")),
		UserAgent: "REST Test Browser",
	}
}

func checkWebPushStatus(t *testing.T, f pinAgentRESTFixture, owner, public, id string) notify.WebPushStatus {
	t.Helper()
	response := f.request(t, owner, http.MethodGet, "/notifications/web-push", nil, http.StatusOK)
	status := decode[notify.WebPushStatus](t, response)
	wantCount := 0
	if id != "" {
		wantCount = 1
	}
	if !status.Enabled || status.PublicKey != public || status.Subscriptions == nil || len(status.Subscriptions) != wantCount ||
		(wantCount == 1 && status.Subscriptions[0].ID != id) {
		t.Fatalf("%s's Web Push status = %s", owner, response.Body)
	}
	return status
}

func TestEmailNotificationChannelRESTCreate(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	for _, row := range []struct {
		kind, endpoint, wantEndpoint, target string
	}{
		{"email_resend", "", "https://api.resend.com", "sender@example.com|recipient@example.com"},
		{"email_smtp", "smtps://smtp.example.com", "smtps://smtp.example.com:465",
			`{"from":"sender@example.com","to":"recipient@example.com","username":"mailer"}`},
	} {
		t.Run(row.kind, func(t *testing.T) {
			const secret = "email-credential"
			response := f.request(t, "alice", http.MethodPost, "/notifications/channels", map[string]string{
				"name": row.kind, "kind": row.kind, "endpoint": row.endpoint, "target": row.target, "secret": secret,
			}, http.StatusCreated)
			channel := decode[notificationChannelResponse](t, response).Channel
			if channel.ID == "" || channel.Kind != row.kind || channel.Endpoint != row.wantEndpoint || channel.Target != row.target ||
				!channel.Enabled || !channel.HasSecret || strings.Contains(response.Body.String(), secret) {
				t.Fatalf("created email channel = %s", response.Body)
			}
		})
	}
}

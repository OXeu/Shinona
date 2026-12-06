package chatops

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

func TestChannelCRUDAndRotation(t *testing.T) {
	ctx := t.Context()
	s, _ := newTestService(t)
	input := CreateInput{
		Name: "  my bot ", Provider: " telegram ", BotToken: " " + testBot + " ", SigningSecret: " " + testSecret + " ",
		AllowedUsers: []string{" 42 ", "", "42", " 43 "}, AllowedChats: []string{" -8 "}, AdminUsers: []string{" 7 "},
	}
	issued, err := s.Create(ctx, testOwner, testAgent, input)
	if err != nil {
		t.Fatal(err)
	}
	ch := issued.Channel
	if ch.Name != "my bot" || ch.Provider != telegram || !ch.Enabled || ch.TransportMode != webhook ||
		ch.PermissionOverride != run.ReadOnly || ch.BotToken != testBot || ch.SigningSecret != testSecret {
		t.Fatalf("unexpected channel config %+v", ch)
	}
	if !slices.Equal(ch.AllowedUsers, []string{"42", "43"}) || !slices.Equal(ch.AllowedChats, []string{"-8"}) ||
		!slices.Equal(ch.AdminUsers, []string{"7"}) {
		t.Fatalf("unexpected channel lists %+v", ch)
	}
	oldToken, ok := strings.CutPrefix(issued.CallbackURL, "https://shinona.example"+hookPath)
	if !ok || !strings.HasPrefix(oldToken, "cho_") || !pinagent.MatchToken(oldToken, ch.TokenHash) {
		t.Fatal("initial callback URL and channel hash do not match")
	}
	assertRedactedChannel(t, ch, oldToken)

	updated, err := s.Update(ctx, testOwner, testAgent, ch.ID, UpdateInput{
		Name: new("  renamed "), AllowedUsers: new([]string{}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "renamed" || len(updated.AllowedUsers) != 0 ||
		updated.BotToken != testBot || updated.SigningSecret != testSecret {
		t.Fatalf("unexpected update %+v", updated)
	}
	cleared, err := s.Update(ctx, testOwner, testAgent, ch.ID, UpdateInput{ClearSigningSecret: true})
	if err != nil || cleared.HasSigningSecret || cleared.SigningSecret != "" || !cleared.HasBotToken {
		t.Fatalf("clear signing secret: %+v, %v", cleared, err)
	}

	rotated, err := s.RotateToken(ctx, testOwner, testAgent, ch.ID)
	if err != nil || rotated.CallbackURL == issued.CallbackURL || rotated.Channel.TokenHash == ch.TokenHash {
		t.Fatalf("token rotation did not issue a fresh token: %v", err)
	}
	newToken := strings.TrimPrefix(rotated.CallbackURL, "https://shinona.example"+hookPath)
	if !pinagent.MatchToken(newToken, rotated.Channel.TokenHash) {
		t.Fatal("rotated callback URL and channel hash do not match")
	}
	router := testRoutes(s)
	postCallback(t, router, issued.CallbackURL, "{}", nil, http.StatusNotFound)
	postCallback(t, router, rotated.CallbackURL, "{}", nil, http.StatusOK)
	assertChannelScopeAndDeletion(t, s, ch.ID)
}

func assertRedactedChannel(t *testing.T, ch pinagent.ChatOpsChannel, token string) {
	t.Helper()
	data, err := json.Marshal(ch)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{token, ch.TokenHash, ch.BotToken, ch.SigningSecret} {
		if strings.Contains(string(data), secret) {
			t.Fatal("channel JSON exposed a credential")
		}
	}
}

func assertChannelScopeAndDeletion(t *testing.T, s *Service, id string) {
	t.Helper()
	ctx := t.Context()
	items, err := s.List(ctx, testOwner, testAgent)
	if err != nil || len(items) != 1 || items[0].ID != id {
		t.Fatalf("list got %d items and error %v", len(items), err)
	}
	if _, err := s.Get(ctx, "another-owner", testAgent, id); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-owner get returned %v", err)
	}
	if _, err := s.Get(ctx, testOwner, "another-agent", id); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-agent get returned %v", err)
	}
	if err := s.Delete(ctx, testOwner, testAgent, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, testOwner, testAgent, id); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("get after delete returned %v", err)
	}
}

func TestChannelValidation(t *testing.T) {
	s, _ := newTestService(t)
	for _, tt := range []struct {
		name  string
		input CreateInput
	}{
		{"missing name", CreateInput{Provider: telegram, BotToken: testBot}},
		{"unknown provider", CreateInput{Name: "bot", Provider: "sms", BotToken: testBot}},
		{"unknown transport", CreateInput{Name: "bot", Provider: telegram, BotToken: testBot, TransportMode: "socket"}},
		{"Slack poll", CreateInput{Name: "bot", Provider: slack, BotToken: testBot, TransportMode: longPoll}},
		{"unsafe permission", CreateInput{Name: "bot", Provider: telegram, BotToken: testBot, PermissionOverride: "FULL_ACCESS"}},
		{"blank bot token", CreateInput{Name: "bot", Provider: telegram, BotToken: " "}},
		{"Feishu needs app ID", CreateInput{Name: "bot", Provider: feishu, BotToken: testBot}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := s.Create(t.Context(), testOwner, testAgent, tt.input); !errors.Is(err, pinagent.ErrInvalid) {
				t.Fatalf("Create() returned %v", err)
			}
		})
	}
}

func TestTelegramWebhook(t *testing.T) {
	s, runner := newTestService(t)
	runner.output = strings.Repeat("界", 4096) + " done"
	replies := make(chan telegramReply, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/bot"+testBot+"/sendMessage" {
			t.Errorf("unexpected Telegram request: %s %s", r.Method, r.URL.Path)
		}
		var payload telegramReply
		decodeProviderRequest(t, r, &payload)
		replies <- payload
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()
	s.TelegramBaseURL = server.URL
	out := createTestChannel(t, s, CreateInput{
		Provider: telegram, AllowedUsers: []string{"8"}, AllowedChats: []string{"-9"}, AdminUsers: []string{"7"},
	})
	router := testRoutes(s)
	headers := http.Header{"X-Telegram-Bot-Api-Secret-Token": {testSecret}}
	body := telegramBody(10, 7, 42, "private", "hello", false)
	postCallback(t, router, out.CallbackURL, body, nil, http.StatusUnauthorized)
	postCallback(t, router, out.CallbackURL, strings.Repeat("x", MaxBodyBytes+1), headers, http.StatusRequestEntityTooLarge)
	postCallback(t, router, out.CallbackURL, telegramBody(11, 7, 42, "private", "bot", true), headers, http.StatusOK)
	postCallback(t, router, out.CallbackURL, telegramBody(12, 9, -9, "group", "denied", false), headers, http.StatusOK)
	assertNoSubmission(t, runner)

	postCallback(t, router, out.CallbackURL, body, headers, http.StatusOK)
	assertSubmission(t, runner, telegram, "hello", run.Workspace)
	receive(t, runner.waiting)
	select {
	case <-replies:
		t.Fatal("Telegram reply arrived before the turn finished")
	default:
	}
	close(runner.finished)
	first, last := receive(t, replies), receive(t, replies)
	if first.ChatID != "42" || first.ReplyToMessageID != 17 || first.ReplyParameters == nil ||
		first.ReplyParameters.MessageID != 17 || utf8.RuneCountInString(first.Text) != 4096 || last.Text != "done" {
		t.Fatal("Telegram reply did not preserve the reply target and Unicode chunk limit")
	}
}

func TestSlackWebhook(t *testing.T) {
	s, runner := newTestService(t)
	replies := make(chan map[string]string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/chat.postMessage" ||
			r.Header.Get("Authorization") != "Bearer "+testBot {
			t.Error("unexpected Slack request")
		}
		var payload map[string]string
		decodeProviderRequest(t, r, &payload)
		replies <- payload
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()
	s.SlackBaseURL = server.URL
	out := createTestChannel(t, s, CreateInput{Provider: slack, AllowedChats: []string{"C1"}})
	router := testRoutes(s)
	challenge := `{"type":"url_verification","challenge":"slack-challenge"}`
	response := postCallback(t, router, out.CallbackURL, challenge, slackHeaders(s.now(), challenge), http.StatusOK)
	assertChallenge(t, response, "slack-challenge")
	body := `{"type":"event_callback","event":{"type":"app_mention","user":"U1","channel":"C1","channel_type":"channel",` +
		`"text":"hello slack","thread_ts":"100.200","ts":"110.200"}}`
	valid := slackHeaders(s.now(), body)
	postCallback(t, router, out.CallbackURL, body+" ", valid, http.StatusUnauthorized)
	postCallback(t, router, out.CallbackURL, body, slackHeaders(s.now().Add(-6*time.Minute), body), http.StatusUnauthorized)
	postCallback(t, router, out.CallbackURL, body, slackHeaders(s.now().Add(6*time.Minute), body), http.StatusUnauthorized)
	bot := strings.Replace(body, `"user":"U1"`, `"user":"U1","bot_id":"B1"`, 1)
	postCallback(t, router, out.CallbackURL, bot, slackHeaders(s.now(), bot), http.StatusOK)
	assertNoSubmission(t, runner)
	postCallback(t, router, out.CallbackURL, body, valid, http.StatusOK)
	assertSubmission(t, runner, slack, "hello slack", run.ReadOnly)
	close(runner.finished)
	payload := receive(t, replies)
	if payload["channel"] != "C1" || payload["text"] != runner.output || payload["thread_ts"] != "100.200" {
		t.Fatalf("unexpected Slack reply %+v", payload)
	}
}

func slackHeaders(at time.Time, body string) http.Header {
	ts := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(testSecret))
	_, _ = io.WriteString(mac, "v0:"+ts+":"+body)
	headers := make(http.Header)
	headers.Set("X-Slack-Request-Timestamp", ts)
	headers.Set("X-Slack-Signature", "v0="+hex.EncodeToString(mac.Sum(nil)))
	return headers
}

func TestProviderClientRejectsPrivateEndpoints(t *testing.T) {
	s := &Service{TelegramBaseURL: "http://127.0.0.1:1"}
	ch := pinagent.ChatOpsChannel{Provider: telegram, BotToken: testBot}
	err := s.reply(t.Context(), ch, InboundMessage{ChatID: "1"}, "hello")
	if !errors.Is(err, httpclient.ErrPrivateEndpoint) || strings.Contains(err.Error(), testBot) {
		t.Fatal("the provider client did not reject the private endpoint with a redacted error")
	}
}

func decodeProviderRequest(t *testing.T, r *http.Request, target any) {
	t.Helper()
	if err := json.UnmarshalRead(r.Body, target); err != nil {
		t.Errorf("decode provider request: %v", err)
	}
}

func assertChallenge(t *testing.T, response *httptest.ResponseRecorder, want string) {
	t.Helper()
	var result map[string]string
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result["challenge"] != want {
		t.Fatalf("challenge response %q, error %v", response.Body, err)
	}
}

func assertSubmission(t *testing.T, runner *testRunner, provider, text, permission string) {
	t.Helper()
	got := receive(t, runner.submitted)
	if got.text != text || got.options.Permission != permission || got.options.Model != "test-model" ||
		got.system.Kind != "chatops" || got.system.Source != provider {
		t.Fatalf("unexpected submission %+v", got)
	}
}

func assertNoSubmission(t *testing.T, runner *testRunner) {
	t.Helper()
	select {
	case got := <-runner.submitted:
		t.Fatalf("unexpected submission %+v", got)
	default:
	}
}

func telegramBody(update, sender, chat int, chatType, text string, bot bool) string {
	return fmt.Sprintf(`{"update_id":%d,"message":{"message_id":17,"text":%q,"chat":{"id":%d,"type":%q},`+
		`"from":{"id":%d,"is_bot":%t}}}`, update, text, chat, chatType, sender, bot)
}

func TestWebhookAdmissionTimeout(t *testing.T) {
	s, _ := newTestService(t)
	out := createTestChannel(t, s, CreateInput{Provider: telegram, AllowedUsers: []string{"7"}})
	s.Agents = blockingLookup{}
	router := testRoutes(s)
	headers := make(http.Header)
	headers.Set("X-Telegram-Bot-Api-Secret-Token", testSecret)
	postCallback(t, router, out.CallbackURL, telegramBody(10, 7, 42, "private", "hello", false), headers,
		http.StatusInternalServerError)
}

type blockingLookup struct{}

func (blockingLookup) GetPinAgent(ctx context.Context, _, _ string) (pinagent.Agent, error) {
	<-ctx.Done()
	return pinagent.Agent{}, ctx.Err()
}

func TestProviderPrivateEndpointsForOwner(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, `{"ok":true,"code":0,"tenant_access_token":"test"}`)
	}))
	defer server.Close()
	s := &Service{
		TelegramBaseURL: server.URL, FeishuBaseURL: server.URL, SlackBaseURL: server.URL,
		AllowPrivateForOwner: func(_ context.Context, owner string) bool { return owner == testOwner },
	}
	ctx := t.Context()
	for _, provider := range []string{telegram, feishu, slack} {
		t.Run(provider, func(t *testing.T) {
			ch := pinagent.ChatOpsChannel{OwnerID: testOwner, Provider: provider, BotToken: testBot}
			msg := InboundMessage{ChatID: "1"}
			if err := s.reply(ctx, ch, msg, "hello"); err != nil {
				t.Fatalf("allowed reply: %v", err)
			}
			for _, owner := range []string{"other-owner", ""} {
				ch.OwnerID = owner
				if err := s.reply(ctx, ch, msg, "hello"); !errors.Is(err, httpclient.ErrPrivateEndpoint) {
					t.Errorf("disallowed reply for owner %q: %v", owner, err)
				}
			}
		})
	}
	if hits.Load() != 4 {
		t.Fatalf("received %d provider requests, want 4", hits.Load())
	}
}

func TestProviderClientSelectionForOwner(t *testing.T) {
	s := &Service{
		AllowPrivateForOwner: func(_ context.Context, owner string) bool { return owner == testOwner },
	}
	ctx := t.Context()
	allowed := s.providerClient(ctx, testOwner)
	if allowed != s.privateClient || s.providerClient(ctx, "other-owner") != s.publicClient || allowed == s.publicClient {
		t.Fatal("owner policies did not select separate clients")
	}
	if s.providerClient(ctx, "") != s.publicClient {
		t.Fatal("ownerless request selected the private client")
	}
}

package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

type testAgentStore struct {
	pinagent.AgentStore
	agent pinagent.Agent
}

func (s testAgentStore) GetPinAgent(_ context.Context, owner, id string) (pinagent.Agent, error) {
	if s.agent.OwnerID != owner || s.agent.ID != id {
		return pinagent.Agent{}, pinagent.ErrNotFound
	}
	return s.agent, nil
}

type testWebhookStore struct {
	mu    sync.Mutex
	hooks map[string]pinagent.Webhook
}

func (s *testWebhookStore) ListWebhooks(_ context.Context, owner, agentID string) ([]pinagent.Webhook, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hooks := []pinagent.Webhook{}
	for _, hook := range s.hooks {
		if hook.OwnerID == owner && hook.PinAgentID == agentID {
			hooks = append(hooks, hook)
		}
	}
	return hooks, nil
}

func (s *testWebhookStore) get(owner, id string) (pinagent.Webhook, error) {
	hook, ok := s.hooks[id]
	if !ok || hook.OwnerID != owner {
		return pinagent.Webhook{}, pinagent.ErrNotFound
	}
	return hook, nil
}

func (s *testWebhookStore) GetWebhook(_ context.Context, owner, id string) (pinagent.Webhook, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.get(owner, id)
}

func (s *testWebhookStore) byHash(hash string) (pinagent.Webhook, error) {
	for _, hook := range s.hooks {
		if hook.TokenHash == hash {
			return hook, nil
		}
	}
	return pinagent.Webhook{}, pinagent.ErrNotFound
}

func (s *testWebhookStore) GetWebhookByTokenHash(_ context.Context, hash string) (pinagent.Webhook, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.byHash(hash)
}

func (s *testWebhookStore) CreateWebhook(_ context.Context, hook pinagent.Webhook) (pinagent.Webhook, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hooks[hook.ID] = hook
	return hook, nil
}

func (s *testWebhookStore) UpdateWebhook(_ context.Context, hook pinagent.Webhook) (pinagent.Webhook, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.get(hook.OwnerID, hook.ID)
	if err != nil {
		return pinagent.Webhook{}, err
	}
	current.Name, current.SecretMode, current.Secret = hook.Name, hook.SecretMode, hook.Secret
	current.TimeoutSeconds, current.ExpiresAt, current.MaxCalls = hook.TimeoutSeconds, hook.ExpiresAt, hook.MaxCalls
	s.hooks[hook.ID] = current
	return current, nil
}

func (s *testWebhookStore) RotateWebhook(_ context.Context, owner, id, hash string) (pinagent.Webhook, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hook, err := s.get(owner, id)
	if err != nil {
		return pinagent.Webhook{}, err
	}
	hook.TokenHash = hash
	s.hooks[id] = hook
	return hook, nil
}

func (s *testWebhookStore) DeleteWebhook(_ context.Context, owner, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.get(owner, id); err != nil {
		return err
	}
	delete(s.hooks, id)
	return nil
}

func (s *testWebhookStore) ConsumeWebhookCall(_ context.Context, hash string, now time.Time) (pinagent.WebhookConsumeResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hook, err := s.byHash(hash)
	if err != nil {
		return pinagent.WebhookConsumeResult{}, err
	}
	if hook.ExpiresAt != nil && !now.Before(*hook.ExpiresAt) {
		delete(s.hooks, hook.ID)
		return pinagent.WebhookConsumeResult{Webhook: hook, Destroyed: true, DestroyReason: "expired"}, pinagent.ErrExpired
	}
	hook.CallCount++
	hook.LastTriggeredAt = &now
	if hook.MaxCalls > 0 && hook.CallCount >= hook.MaxCalls {
		delete(s.hooks, hook.ID)
		return pinagent.WebhookConsumeResult{Webhook: hook, Destroyed: true, DestroyReason: "call_limit_reached"}, nil
	}
	s.hooks[hook.ID] = hook
	return pinagent.WebhookConsumeResult{Webhook: hook}, nil
}

func (s *testWebhookStore) SweepExpiredWebhooks(_ context.Context, now time.Time, limit int) ([]pinagent.Webhook, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var expired []pinagent.Webhook
	for id, hook := range s.hooks {
		if len(expired) == limit {
			break
		}
		if hook.ExpiresAt != nil && !now.Before(*hook.ExpiresAt) {
			expired = append(expired, hook)
			delete(s.hooks, id)
		}
	}
	return expired, nil
}

type submittedTurn struct {
	Owner, Session, Text string
	System               run.SystemMessage
	Options              run.Options
}

type testSubmitter struct {
	mu    sync.Mutex
	turns []submittedTurn
}

func (s *testSubmitter) SubmitSystem(
	_ context.Context, owner, session, text string, system run.SystemMessage, options run.Options,
) (run.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turns = append(s.turns, submittedTurn{Owner: owner, Session: session, Text: text, System: system, Options: options})
	return run.Run{ID: fmt.Sprintf("run-%d", len(s.turns))}, nil
}

func (s *testSubmitter) submitted() []submittedTurn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.turns)
}

type fixture struct {
	service   *Service
	router    *gin.Engine
	agent     pinagent.Agent
	submitter *testSubmitter
	clock     atomic.Int64
}

func newFixture() *fixture {
	f := &fixture{
		agent: pinagent.Agent{
			ID: "agent", OwnerID: "owner", SessionID: "session", Name: "Automation",
			Model: "automation-model", EnabledTools: []string{"bash"}, EnabledPlugins: []string{run.PluginWebhook},
		},
		router: gin.New(), submitter: &testSubmitter{},
	}
	f.clock.Store(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixNano())
	f.service = &Service{
		Agents: testAgentStore{agent: f.agent}, Webhooks: &testWebhookStore{hooks: make(map[string]pinagent.Webhook)},
		Submitter: f.submitter, Origin: func() string { return "https://shinona.example///" },
		Now: func() time.Time { return time.Unix(0, f.clock.Load()) },
	}
	f.service.Routes(f.router)
	return f
}

func (f *fixture) create(t *testing.T, input CreateInput) IssuedWebhook {
	t.Helper()
	hook, err := f.service.Create(t.Context(), f.agent.OwnerID, f.agent.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	return hook
}

func (f *fixture) post(hookURL, body string, headers http.Header) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, hookURL, strings.NewReader(body))
	for key, values := range headers {
		request.Header[key] = values
	}
	response := httptest.NewRecorder()
	f.router.ServeHTTP(response, request)
	return response
}

func assertHTTP(t *testing.T, response *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if response.Code != status || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("HTTP %d, headers %v, body %s, want HTTP %d and no-store", response.Code, response.Header(), response.Body, status)
	}
	if code != "" {
		body := decode[struct{ Code string }](t, response.Body.String())
		if body.Code != code {
			t.Fatalf("error code %q, want %q", body.Code, code)
		}
	}
}

func decode[T any](t *testing.T, text string) T {
	t.Helper()
	var value T
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatalf("decode %q: %v", text, err)
	}
	return value
}

func triggerPath(t *testing.T, hookURL string) string {
	t.Helper()
	parsed, err := url.Parse(hookURL)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.Path
}

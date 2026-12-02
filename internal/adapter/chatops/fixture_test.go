package chatops

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

const (
	testOwner   = "owner"
	testAgent   = "agent"
	testSession = "session"
	testBot     = "123:bot-token"
	testSecret  = "signing-secret"
)

type testStore struct {
	mu       sync.Mutex
	channels map[string]pinagent.ChatOpsChannel
}

func (s *testStore) ListChatOpsChannels(_ context.Context, owner, agent string) ([]pinagent.ChatOpsChannel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var channels []pinagent.ChatOpsChannel
	for _, ch := range s.channels {
		if ch.OwnerID == owner && ch.PinAgentID == agent {
			channels = append(channels, ch)
		}
	}
	return channels, nil
}

func (s *testStore) ListEnabledLongPollChatOps(context.Context) ([]pinagent.ChatOpsChannel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var channels []pinagent.ChatOpsChannel
	for _, ch := range s.channels {
		if ch.Enabled && ch.TransportMode == longPoll {
			channels = append(channels, ch)
		}
	}
	return channels, nil
}

func (s *testStore) GetChatOpsChannel(_ context.Context, owner, id string) (pinagent.ChatOpsChannel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch, ok := s.channels[id]
	if !ok || ch.OwnerID != owner {
		return pinagent.ChatOpsChannel{}, pinagent.ErrNotFound
	}
	return ch, nil
}

func (s *testStore) GetChatOpsChannelByTokenHash(_ context.Context, tokenHash string) (pinagent.ChatOpsChannel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ch := range s.channels {
		if ch.TokenHash == tokenHash {
			return ch, nil
		}
	}
	return pinagent.ChatOpsChannel{}, pinagent.ErrNotFound
}

func (s *testStore) CreateChatOpsChannel(_ context.Context, ch pinagent.ChatOpsChannel) (pinagent.ChatOpsChannel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.channels[ch.ID] = ch
	return ch, nil
}

func (s *testStore) UpdateChatOpsChannel(_ context.Context, ch pinagent.ChatOpsChannel) (pinagent.ChatOpsChannel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.channels[ch.ID]
	if !ok || current.OwnerID != ch.OwnerID {
		return pinagent.ChatOpsChannel{}, pinagent.ErrNotFound
	}
	ch.PinAgentID, ch.TokenHash = current.PinAgentID, current.TokenHash
	s.channels[ch.ID] = ch
	return ch, nil
}

func (s *testStore) RotateChatOpsToken(_ context.Context, owner, id, hash string) (pinagent.ChatOpsChannel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch, ok := s.channels[id]
	if !ok || ch.OwnerID != owner {
		return pinagent.ChatOpsChannel{}, pinagent.ErrNotFound
	}
	ch.TokenHash = hash
	s.channels[id] = ch
	return ch, nil
}

func (s *testStore) DeleteChatOpsChannel(_ context.Context, owner, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch, ok := s.channels[id]
	if !ok || ch.OwnerID != owner {
		return pinagent.ErrNotFound
	}
	delete(s.channels, id)
	return nil
}

type testAgentLookup struct{}

func (testAgentLookup) GetPinAgent(_ context.Context, owner, id string) (pinagent.Agent, error) {
	if owner != testOwner || id != testAgent {
		return pinagent.Agent{}, pinagent.ErrNotFound
	}
	return pinagent.Agent{OwnerID: owner, ID: id, SessionID: testSession, Model: "test-model"}, nil
}

type submission struct {
	text    string
	system  run.SystemMessage
	options run.Options
}

type testRunner struct {
	submitted chan submission
	waiting   chan struct{}
	finished  chan struct{}
	output    string
}

func (r *testRunner) SubmitSystem(_ context.Context, owner, session, text string, system run.SystemMessage, opts run.Options,
) (run.Run, error) {
	if owner != testOwner || session != testSession {
		return run.Run{}, fmt.Errorf("unexpected submission scope %q/%q", owner, session)
	}
	r.submitted <- submission{text: text, system: system, options: opts}
	return run.Run{ID: "turn", Status: run.Queued}, nil
}

func (r *testRunner) WaitRun(ctx context.Context, owner, session, id string) (run.Run, error) {
	if owner != testOwner || session != testSession || id != "turn" {
		return run.Run{}, fmt.Errorf("unexpected wait scope %q/%q/%q", owner, session, id)
	}
	r.waiting <- struct{}{}
	select {
	case <-r.finished:
		return run.Run{ID: id, Status: run.Succeeded, Output: r.output}, nil
	case <-ctx.Done():
		return run.Run{}, ctx.Err()
	}
}

func newTestService(t *testing.T) (*Service, *testRunner) {
	t.Helper()
	runner := &testRunner{
		submitted: make(chan submission, 10), waiting: make(chan struct{}, 10),
		finished: make(chan struct{}), output: "Agent reply",
	}
	s := &Service{
		Agents: testAgentLookup{}, Channels: &testStore{channels: make(map[string]pinagent.ChatOpsChannel)},
		Runner: runner, AllowPrivateEndpoints: true, Lifetime: t.Context(),
		Origin: func() string { return "https://shinona.example/" },
		Now:    func() time.Time { return time.Unix(1_750_000_000, 0) },
	}
	t.Cleanup(s.Wait)
	return s, runner
}

func createTestChannel(t *testing.T, s *Service, input CreateInput) IssuedChannel {
	t.Helper()
	input.Name, input.BotToken, input.SigningSecret = "Test channel", testBot, testSecret
	out, err := s.Create(t.Context(), testOwner, testAgent, input)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func testRoutes(s *Service) *gin.Engine {
	router := gin.New()
	s.Routes(router)
	return router
}

func postCallback(t *testing.T, router http.Handler, callbackURL, body string, headers http.Header,
	want int,
) *httptest.ResponseRecorder {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, callbackURL, strings.NewReader(body))
	if headers != nil {
		req.Header = headers.Clone()
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code != want {
		t.Fatalf("callback status is %d, want %d, body %s", response.Code, want, response.Body)
	}
	return response
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ChatOps")
		var zero T
		return zero
	}
}

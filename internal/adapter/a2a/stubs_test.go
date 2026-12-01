package a2a

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

const account = "account"
const bearer = "test-a2a-token"

type agentMemory struct {
	pinagent.AgentStore
	agents []pinagent.Agent
}

func (m agentMemory) ListPinAgents(_ context.Context, owner string) ([]pinagent.Agent, error) {
	out := make([]pinagent.Agent, 0)
	for _, agent := range m.agents {
		if agent.OwnerID == owner {
			out = append(out, agent)
		}
	}
	return out, nil
}

func (m agentMemory) GetPinAgent(_ context.Context, owner, id string) (pinagent.Agent, error) {
	for _, agent := range m.agents {
		if agent.OwnerID == owner && agent.ID == id {
			return agent, nil
		}
	}
	return pinagent.Agent{}, pinagent.ErrNotFound
}

func (m agentMemory) GetPinAgentByA2ATokenHash(_ context.Context, id, hash string) (pinagent.Agent, error) {
	for _, agent := range m.agents {
		if agent.ID == id && agent.A2ATokenHash == hash {
			return agent, nil
		}
	}
	return pinagent.Agent{}, pinagent.ErrNotFound
}

type memory struct {
	mu      sync.Mutex
	peers   map[string]pinagent.A2APeer
	tasks   map[string]pinagent.A2ATask
	targets map[targetLink]bool
}

type targetLink struct {
	owner, source, target string
}

func (m *memory) ListA2ATargetAgentIDs(_ context.Context, owner, source string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for link := range m.targets {
		if link.owner == owner && link.source == source {
			ids = append(ids, link.target)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

func (m *memory) SetA2ATargetAgent(_ context.Context, owner, source, target string, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	link := targetLink{owner: owner, source: source, target: target}
	if enabled {
		m.targets[link] = true
	} else {
		delete(m.targets, link)
	}
	return nil
}

func (m *memory) ListA2APeers(_ context.Context, owner string) ([]pinagent.A2APeer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []pinagent.A2APeer
	for _, peer := range m.peers {
		if peer.OwnerID == owner {
			out = append(out, peer)
		}
	}
	return out, nil
}

func (m *memory) GetA2APeer(_ context.Context, owner, id string) (pinagent.A2APeer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	peer, ok := m.peers[id]
	if !ok || peer.OwnerID != owner {
		return pinagent.A2APeer{}, pinagent.ErrNotFound
	}
	return peer, nil
}

func (m *memory) CreateA2APeer(_ context.Context, peer pinagent.A2APeer) (pinagent.A2APeer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.peers[peer.ID]; ok {
		return pinagent.A2APeer{}, pinagent.ErrConflict
	}
	peer.CreatedAt, peer.UpdatedAt = time.Now().UTC(), time.Now().UTC()
	m.peers[peer.ID] = peer
	return peer, nil
}

func (m *memory) UpdateA2APeer(_ context.Context, peer pinagent.A2APeer) (pinagent.A2APeer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if saved, ok := m.peers[peer.ID]; !ok || saved.OwnerID != peer.OwnerID {
		return pinagent.A2APeer{}, pinagent.ErrNotFound
	}
	peer.UpdatedAt = time.Now().UTC()
	m.peers[peer.ID] = peer
	return peer, nil
}

func (m *memory) DeleteA2APeer(_ context.Context, owner, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if peer, ok := m.peers[id]; !ok || peer.OwnerID != owner {
		return pinagent.ErrNotFound
	}
	delete(m.peers, id)
	return nil
}

func (m *memory) CreateA2ATask(_ context.Context, task pinagent.A2ATask) (pinagent.A2ATask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.tasks[task.ID]; ok {
		return pinagent.A2ATask{}, pinagent.ErrConflict
	}
	task.CreatedAt, task.UpdatedAt = time.Now().UTC(), time.Now().UTC()
	m.tasks[task.ID] = task
	return task, nil
}

func (m *memory) GetA2ATask(_ context.Context, owner, id string) (pinagent.A2ATask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	task, ok := m.tasks[id]
	if !ok || task.OwnerID != owner {
		return pinagent.A2ATask{}, pinagent.ErrNotFound
	}
	return task, nil
}

func (m *memory) UpdateA2ATask(_ context.Context, task pinagent.A2ATask) (pinagent.A2ATask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if saved, ok := m.tasks[task.ID]; !ok || saved.OwnerID != task.OwnerID {
		return pinagent.A2ATask{}, pinagent.ErrNotFound
	}
	task.UpdatedAt = time.Now().UTC()
	m.tasks[task.ID] = task
	return task, nil
}

func (m *memory) ListA2ATasks(_ context.Context, owner, agent string, _ int) ([]pinagent.A2ATask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []pinagent.A2ATask
	for _, task := range m.tasks {
		if task.OwnerID == owner && task.PinAgentID == agent {
			out = append(out, task)
		}
	}
	return out, nil
}

func (m *memory) ListPendingA2ATasks(_ context.Context) ([]pinagent.A2ATask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []pinagent.A2ATask
	for _, task := range m.tasks {
		if task.State == stateSubmitted || task.State == stateWorking {
			out = append(out, task)
		}
	}
	return out, nil
}

type submission struct {
	owner   string
	session string
	body    string
	system  run.SystemMessage
	options run.Options
}

type runnerStub struct {
	submitted chan submission
	path      []string
	wait      func(context.Context, string, string, string) (run.Run, error)
	stop      func(context.Context, string, string, string) error
}

func (r *runnerStub) ActiveTurnPathHops(context.Context, string, string) ([]string, error) {
	return r.path, nil
}

func (r *runnerStub) SubmitSystem(
	ctx context.Context, owner, session, text string, system run.SystemMessage, options run.Options,
) (run.Run, error) {
	select {
	case r.submitted <- submission{owner: owner, session: session, body: text, system: system, options: options}:
		return run.Run{ID: "run-" + system.TaskID}, nil
	case <-ctx.Done():
		return run.Run{}, ctx.Err()
	}
}

func (r *runnerStub) WaitRun(ctx context.Context, owner, session, id string) (run.Run, error) {
	if r.wait != nil {
		return r.wait(ctx, owner, session, id)
	}
	return run.Run{ID: id, Status: run.Succeeded, Output: "reply <&>"}, nil
}

func (r *runnerStub) Stop(ctx context.Context, owner, session, id string) error {
	if r.stop != nil {
		return r.stop(ctx, owner, session, id)
	}
	return fmt.Errorf("unexpected stop of run %s", id)
}

func newTestService(t *testing.T) (*Service, *memory, *runnerStub) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	store := &memory{
		peers: make(map[string]pinagent.A2APeer), tasks: make(map[string]pinagent.A2ATask), targets: make(map[targetLink]bool),
	}
	runner := &runnerStub{submitted: make(chan submission, 10)}
	hash := pinagent.HashToken(bearer)
	service := &Service{
		Agents: agentMemory{agents: []pinagent.Agent{
			{
				ID: "caller", OwnerID: account, SessionID: "session-a", Name: "Caller", A2ATokenHash: hash,
				EnabledPlugins: []string{run.PluginA2A},
			},
			{
				ID: "target", OwnerID: account, SessionID: "session-b", Name: "Target", Description: "Target description",
				EnabledPlugins: []string{run.PluginA2A}, EnabledTools: []string{"read"}, A2ATokenHash: hash,
			},
			{ID: "disabled", OwnerID: account, SessionID: "session-c", Name: "Disabled", A2ATokenHash: hash},
			{ID: "other", OwnerID: "other-account", SessionID: "session-d", EnabledPlugins: []string{run.PluginA2A}},
		}},
		Peers: store, Tasks: store, Targets: store, Runner: runner, AllowPrivateEndpoints: true,
		Origin: func() string { return "https://shinona.example" }, Lifetime: ctx,
		Timeout: 4 * time.Second, AsyncTimeout: 4 * time.Second,
	}
	t.Cleanup(func() {
		cancel()
		service.Wait()
	})
	return service, store, runner
}

func setTestTarget(t *testing.T, service *Service, enabled bool) {
	t.Helper()
	if err := service.SetTargetAgent(t.Context(), account, "caller", "target", enabled); err != nil {
		t.Fatal(err)
	}
}

func nextSubmission(t *testing.T, runner *runnerStub) submission {
	t.Helper()
	select {
	case submitted := <-runner.submitted:
		return submitted
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a system turn")
		return submission{}
	}
}

type remoteTestServer struct {
	url    string
	client *http.Client
}

func newRemoteTestServer(t *testing.T, service *Service, handler http.Handler) remoteTestServer {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err == nil {
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(handler)
		t.Cleanup(server.Close)
		return remoteTestServer{url: server.URL, client: server.Client()}
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	t.Log("Loopback sockets are unavailable. Exercising HTTP through an in-memory transport.")
	client := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		if req.Body != nil {
			defer req.Body.Close()
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response.Result(), nil
	})}
	service.HTTPClient = client
	return remoteTestServer{url: "http://127.0.0.1:8089", client: client}
}

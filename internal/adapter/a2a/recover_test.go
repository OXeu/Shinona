package a2a

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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

func TestRecoverSubmittedTasks(t *testing.T) {
	service, store, runner := newTestService(t)
	for _, direction := range []string{"inbound", "outbound"} {
		store.tasks[direction] = pinagent.A2ATask{
			ID: direction, OwnerID: account, PinAgentID: "caller", Direction: direction,
			State: stateSubmitted, CreatedAt: time.Now(), RunID: "unconfirmed",
		}
	}
	if err := service.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	service.Wait()
	for _, id := range []string{"inbound", "outbound"} {
		task := recoveredTask(t, store, id, stateFailed)
		if task.ErrorText != "Service restarted before A2A delivery completed" {
			t.Errorf("unexpected restart error: %q", task.ErrorText)
		}
	}
	if len(runner.submitted) != 0 {
		t.Fatal("submitted tasks generated a callback")
	}
}

func TestSynchronousOutboundStaysSubmitted(t *testing.T) {
	for _, kind := range []string{"agent", "peer"} {
		t.Run(kind, func(t *testing.T) {
			service, store, runner := newTestService(t)
			checkSubmitted := func(ctx context.Context) {
				t.Helper()
				pending, err := store.ListPendingA2ATasks(ctx)
				if err != nil || len(pending) != 1 || pending[0].State != stateSubmitted ||
					pending[0].RunID != "" || pending[0].RemoteTaskID != "" {
					t.Errorf("synchronous send while waiting: %+v (%v)", pending, err)
				}
			}
			targetID := "target"
			if kind == "agent" {
				setTestTarget(t, service, true)
				runner.wait = func(ctx context.Context, _, _, id string) (run.Run, error) {
					checkSubmitted(ctx)
					return run.Run{ID: id, Status: run.Succeeded, Output: "sync reply"}, nil
				}
			} else {
				targetID = "peer-id"
				server := newRemoteTestServer(t, service, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var req rpcRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					checkSubmitted(r.Context())
					task := pinagent.A2ATask{ID: "remote-id", State: stateWorking}
					if req.Method == "GetTask" {
						task.State, task.ReplyText = stateCompleted, "sync reply"
					}
					result := encodeTask(task, false)
					writeJSON(t, w, map[string]any{"jsonrpc": rpcVersion, "id": req.ID, "result": result})
				}))
				service.HTTPClient = server.client
				store.peers[targetID] = pinagent.A2APeer{ID: targetID, OwnerID: account, Endpoint: server.url, Enabled: true}
			}
			receipt, err := service.Send(t.Context(), account, "caller", SendRequest{
				TargetKind: kind, TargetID: targetID, Text: "sync request", Wait: true,
			})
			if err != nil || receipt.State != "replied" || receipt.Reply != "sync reply" {
				t.Fatalf("unexpected synchronous receipt: %+v (%v)", receipt, err)
			}
			recoveredTask(t, store, receipt.ID, stateCompleted)
		})
	}
}

func TestRecoverInboundTask(t *testing.T) {
	service, store, runner := newTestService(t)
	task := pinagent.A2ATask{
		ID: "inbound", OwnerID: account, PinAgentID: "target", Direction: "inbound",
		State: stateWorking, RunID: "persisted-run", CreatedAt: time.Now().Add(-time.Second),
	}
	store.tasks[task.ID] = task
	runner.wait = func(ctx context.Context, owner, session, id string) (run.Run, error) {
		assertRecoveryWait(t, ctx, owner, session, id, task, service.AsyncTimeout)
		return run.Run{ID: id, Status: run.Succeeded, Output: "resumed inbound reply"}, nil
	}
	if err := service.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	service.Wait()
	router := gin.New()
	service.Routes(router)
	for _, method := range []string{"GetTask", "tasks/get"} {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":{"id":%q}}`, method, task.ID)
		state := stateCompleted
		if method == "GetTask" {
			state = "TASK_STATE_COMPLETED"
		}
		assertReply(t, unpackTask(t, invokeRPC(t, router, "target", body)), state, "resumed inbound reply")
	}
	if len(runner.submitted) != 0 {
		t.Fatal("recovered inbound task submitted another turn")
	}
}

func TestRecoverLocalOutboundTaskOnce(t *testing.T) {
	service, store, runner := newTestService(t)
	task := pinagent.A2ATask{
		ID: "local", OwnerID: account, PinAgentID: "caller", Direction: "outbound",
		TargetKind: "agent", TargetID: "target", TargetName: "Target",
		State: stateWorking, RunID: "persisted-local-run", CreatedAt: time.Now(),
	}
	store.tasks[task.ID] = task
	var waits atomic.Int32
	finish := make(chan struct{})
	runner.wait = func(ctx context.Context, owner, session, id string) (run.Run, error) {
		waits.Add(1)
		assertRecoveryWait(t, ctx, owner, session, id, task, service.AsyncTimeout)
		select {
		case <-finish:
			return run.Run{ID: id, Status: run.Succeeded, Output: "resumed local reply"}, nil
		case <-ctx.Done():
			return run.Run{}, ctx.Err()
		}
	}
	var recoveries sync.WaitGroup
	for range 4 {
		recoveries.Go(func() {
			if err := service.Recover(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	recoveries.Wait()
	close(finish)
	assertRecoveredCallback(t, runner, task, "resumed local reply", "", []string{"caller", "target"})
	service.watchers.Wait()
	service.Tasks = pendingSnapshotStore{TaskStore: store, task: task}
	if err := service.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	service.Wait()
	if settled := recoveredTask(t, store, task.ID, stateCompleted); settled.ReplyText != "resumed local reply" {
		t.Fatalf("unexpected recovered reply: %+v", settled)
	}
	if waits.Load() != 1 || len(runner.submitted) != 0 {
		t.Fatalf("recovered task ran %d waits and left %d extra callbacks", waits.Load(), len(runner.submitted))
	}
}

// pendingSnapshotStore models a pending list read just before the watcher settled the task.
type pendingSnapshotStore struct {
	pinagent.TaskStore
	task pinagent.A2ATask
}

func (s pendingSnapshotStore) ListPendingA2ATasks(context.Context) ([]pinagent.A2ATask, error) {
	return []pinagent.A2ATask{s.task}, nil
}

func TestRecoverExternalOutboundTasks(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		methods    []string
	}{
		{"A2A 1.0 peer", "peer", []string{"GetTask"}},
		{"A2A 0.3 peer", "peer", []string{"GetTask", "tasks/get", "tasks/get"}},
		{"card URL", "card_url", []string{"GET /card", "GetTask"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, store, runner := newTestService(t)
			service.AllowPrivateEndpoints = false
			service.AllowPrivateForOwner = func(_ context.Context, owner string) bool { return owner == account }
			requests := make(chan string, 10)
			var polls atomic.Int32
			server := newRemoteTestServer(t, service, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/card" {
					requests <- "GET /card"
					writeJSON(t, w, AgentCard{URL: "/rpc"})
					return
				}
				var req rpcRequest
				var params taskParams
				if r.Method != http.MethodPost || r.URL.Path != "/rpc" ||
					json.NewDecoder(r.Body).Decode(&req) != nil ||
					json.Unmarshal(req.Params, &params) != nil || params.ID != "remote-id" {
					t.Errorf("unexpected recovery request: %s %s, %+v", r.Method, r.URL.Path, req)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				requests <- req.Method
				if tc.kind == "peer" && r.Header.Get("Authorization") != "Bearer "+bearer {
					t.Error("recovery omitted the peer bearer token")
				}
				old := req.Method == "tasks/get"
				if got := r.Header.Get(a2aVersion); (old && got != legacy) || (!old && got != current) {
					t.Errorf("unexpected version header for %s: %q", req.Method, got)
				}
				response := rpcResponse{JSONRPC: rpcVersion, ID: req.ID}
				count := polls.Add(1)
				switch {
				case len(tc.methods) == 3 && count == 1:
					response.Error = &rpcError{Code: noSuchMethod, Message: "Method not found"}
				case old && count == 2:
					response.Result = json.RawMessage(`{"id":"remote-id","status":{"state":"working"}}`)
				case old:
					response.Result = json.RawMessage(`{"id":"remote-id","status":{"state":"completed"},
						"artifacts":[{"parts":[{"kind":"text","text":"remote reply"}]}]}`)
				default:
					response.Result = json.RawMessage(`{"id":"remote-id","status":{"state":"TASK_STATE_COMPLETED"},
						"artifacts":[{"parts":[{"text":"remote reply"}]}]}`)
				}
				writeJSON(t, w, response)
			}))
			service.HTTPClient = server.client
			targetID := server.url + "/card"
			if tc.kind == "peer" {
				targetID = "peer-id"
				store.peers[targetID] = pinagent.A2APeer{
					ID: targetID, OwnerID: account, Endpoint: server.url + "/rpc", AuthToken: bearer, Enabled: true,
				}
			}
			task := pinagent.A2ATask{
				ID: "external", OwnerID: account, PinAgentID: "caller", Direction: "outbound",
				TargetKind: tc.kind, TargetID: targetID, TargetName: "Remote",
				State: stateWorking, RemoteTaskID: "remote-id", CreatedAt: time.Now(),
			}
			store.tasks[task.ID] = task
			if err := service.Recover(t.Context()); err != nil {
				t.Fatal(err)
			}
			assertRecoveredCallback(t, runner, task, "remote reply", "", []string{"caller"})
			service.Wait()
			if settled := recoveredTask(t, store, task.ID, stateCompleted); settled.ReplyText != "remote reply" {
				t.Fatalf("unexpected recovered reply: %+v", settled)
			}
			close(requests)
			var methods []string
			for method := range requests {
				methods = append(methods, method)
			}
			if !slices.Equal(methods, tc.methods) {
				t.Fatalf("remote requests: %v, want %v", methods, tc.methods)
			}
		})
	}
}

func TestRecoverExpiredTask(t *testing.T) {
	service, store, runner := newTestService(t)
	task := pinagent.A2ATask{
		ID: "expired", OwnerID: account, PinAgentID: "caller", Direction: "outbound",
		TargetKind: "agent", TargetID: "target", TargetName: "Target",
		State: stateWorking, RunID: "persisted-run", CreatedAt: time.Now().Add(-2 * service.AsyncTimeout),
	}
	store.tasks[task.ID] = task
	runner.wait = func(context.Context, string, string, string) (run.Run, error) {
		t.Error("waited on a task after its deadline")
		return run.Run{}, nil
	}
	if err := service.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	const reason = "Timed out waiting for the A2A turn"
	assertRecoveredCallback(t, runner, task, reason, reason, []string{"caller", "target"})
	if settled := recoveredTask(t, store, task.ID, stateFailed); settled.ErrorText != reason {
		t.Fatalf("unexpected timeout: %+v", settled)
	}
}

func TestRecoverMissingTaskLinks(t *testing.T) {
	for _, tc := range []struct {
		direction, agent, kind, target, reason string
		path                                   []string
	}{
		{"inbound", "missing", "peer", "", "The Pin Agent no longer exists", nil},
		{"inbound", "target", "peer", "", "The A2A turn ID is missing", nil},
		{"outbound", "missing", "agent", "target", "The Pin Agent no longer exists", nil},
		{"outbound", "caller", "agent", "missing", "The target Pin Agent no longer exists", []string{"caller", "missing"}},
		{"outbound", "caller", "agent", "target", "The A2A turn ID is missing", []string{"caller", "target"}},
		{"outbound", "caller", "peer", "peer-id", "The remote A2A task ID is missing", []string{"caller"}},
	} {
		t.Run(tc.direction+"/"+tc.reason, func(t *testing.T) {
			service, store, runner := newTestService(t)
			task := pinagent.A2ATask{
				ID: "broken", OwnerID: account, PinAgentID: tc.agent, Direction: tc.direction,
				TargetKind: tc.kind, TargetID: tc.target, State: stateWorking, CreatedAt: time.Now(),
			}
			store.tasks[task.ID] = task
			if err := service.Recover(t.Context()); err != nil {
				t.Fatal(err)
			}
			if tc.path != nil {
				assertRecoveredCallback(t, runner, task, tc.reason, tc.reason, tc.path)
			}
			service.Wait()
			if settled := recoveredTask(t, store, task.ID, stateFailed); settled.ErrorText != tc.reason {
				t.Fatalf("unexpected failure: %+v", settled)
			}
			if len(runner.submitted) != 0 {
				t.Fatal("task generated an extra callback")
			}
		})
	}
}

func recoveredTask(t *testing.T, store *memory, id, state string) pinagent.A2ATask {
	t.Helper()
	task, err := store.GetA2ATask(t.Context(), account, id)
	if err != nil || task.State != state {
		t.Fatalf("task %q: got %+v (%v), want state %q", id, task, err, state)
	}
	return task
}

func assertRecoveryWait(t *testing.T, ctx context.Context, owner, session, id string, task pinagent.A2ATask, timeout time.Duration) {
	t.Helper()
	deadline, ok := ctx.Deadline()
	if owner != account || session != "session-b" || id != task.RunID || !ok || !deadline.Equal(task.CreatedAt.Add(timeout)) {
		t.Errorf("waited on %s/%s/%s until %v for task %+v", owner, session, id, deadline, task)
	}
}

func assertRecoveredCallback(t *testing.T, runner *runnerStub, task pinagent.A2ATask, body, reason string, path []string) {
	t.Helper()
	callback := nextSubmission(t, runner)
	sourceID := ""
	if task.TargetKind == "agent" {
		sourceID = task.TargetID
	}
	system := callback.system
	if callback.owner != task.OwnerID || callback.session != "session-a" || callback.body != body ||
		system.Kind != "a2a" || system.TaskID != task.ID || system.Caller != task.TargetName ||
		system.CallerAgentID != sourceID || system.Reason != reason || !slices.Equal(system.PathHops, path) ||
		!strings.Contains(run.FormatSystemMessageXML(&system, body), `<system-message type="a2a"`) {
		t.Fatalf("unexpected recovered callback: %+v", callback)
	}
}

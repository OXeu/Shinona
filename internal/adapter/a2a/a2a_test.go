package a2a

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
	"github.com/gin-gonic/gin"
)

func TestAgentCard(t *testing.T) {
	service, _, _ := newTestService(t)
	agent, err := service.Agents.GetPinAgent(t.Context(), account, "target")
	if err != nil {
		t.Fatal(err)
	}
	cardURL, endpoint := service.AccessURLs(agent.ID)
	card := BuildAgentCard(service.Origin()+"/", agent)
	if cardURL != "https://shinona.example/api/pin-agents/target/agent-card.json" ||
		card.URL != endpoint || card.Name != agent.Name || card.Description != agent.Description ||
		card.ProtocolVersion != legacy || card.Capabilities.Streaming || len(card.SupportedInterfaces) != 2 ||
		card.SupportedInterfaces[0] != (AgentInterface{URL: endpoint, ProtocolBinding: jsonRPC, ProtocolVersion: current}) ||
		card.SupportedInterfaces[1].ProtocolVersion != legacy || len(card.Skills) != 1 {
		t.Fatalf("unexpected Agent Card: %+v", card)
	}
	body, err := json.Marshal(card)
	if err != nil || strings.Contains(string(body), agent.A2ATokenHash) || !strings.Contains(string(body), "httpAuthSecurityScheme") {
		t.Fatalf("unexpected Agent Card JSON: %s (%v)", body, err)
	}
}

func TestInboundRPC(t *testing.T) {
	service, store, runner := newTestService(t)
	router := gin.New()
	service.Routes(router)
	getCard := func(agent, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, agentPath+agent+cardPath, nil)
		req.Header.Set("Authorization", token)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		return response
	}
	for _, auth := range []string{"", "Basic " + bearer, "Bearer wrong", "Bearer " + bearer + " extra"} {
		if res := getCard("target", auth); res.Code != http.StatusUnauthorized || res.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Fatalf("invalid authorization %q: %d %s", auth, res.Code, res.Body)
		}
	}
	if res := getCard("disabled", "Bearer "+bearer); res.Code != http.StatusForbidden {
		t.Fatalf("disabled agent card: %d %s", res.Code, res.Body)
	}
	if res := getCard("target", "bearer "+bearer); res.Code != http.StatusOK ||
		res.Header().Get("Cache-Control") != "private, no-store" || !strings.Contains(res.Body.String(), "Target description") {
		t.Fatalf("authenticated agent card: %d %s", res.Code, res.Body)
	}
	unauthorized := postRPC(router, "target", "wrong", `{"jsonrpc":"2.0","id":9,"method":"GetTask"}`)
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized RPC: %d %s", unauthorized.Code, unauthorized.Body)
	}

	response := invokeRPC(t, router, "target", `{
		"jsonrpc":"2.0","id":9007199254740993,"method":"SendMessage",
		"params":{"message":{"role":"ROLE_USER","parts":[{"text":"<request>"},{"text":"second part"}]},
		"metadata":{"callerName":"External & caller","callerAgentId":"external","path":["upstream"]}}}`)
	var result sendResult
	if response.Error != nil || string(response.ID) != "9007199254740993" ||
		json.Unmarshal(response.Result, &result) != nil || result.Task == nil {
		t.Fatalf("unexpected SendMessage response: %+v", response)
	}
	task := *result.Task
	assertReply(t, task, "TASK_STATE_COMPLETED", "reply <&>")
	submitted := nextSubmission(t, runner)
	if submitted.session != "session-b" || submitted.owner != account || !submitted.options.A2A ||
		submitted.body != "<request>\nsecond part" || submitted.system.Kind != "a2a" ||
		submitted.system.Caller != "External & caller" || submitted.system.CallerAgentID != "external" ||
		submitted.system.TaskID != task.ID || !slices.Equal(submitted.system.PathHops, []string{"upstream"}) {
		t.Fatalf("unexpected inbound submission: %+v", submitted)
	}
	if xml := run.FormatSystemMessageXML(&submitted.system, submitted.body); !strings.Contains(xml, "&lt;request&gt;") ||
		!strings.Contains(xml, `caller="External &amp; caller"`) {
		t.Fatalf("inbound system message did not escape XML: %s", xml)
	}
	record, err := store.GetA2ATask(t.Context(), account, task.ID)
	if err != nil || record.Direction != "inbound" || record.PinAgentID != "target" ||
		record.RunID != "run-"+task.ID || record.State != stateCompleted {
		t.Fatalf("unexpected inbound record: %+v, %v", record, err)
	}

	request := fmt.Sprintf(`{"jsonrpc":"2.0","id":"query","method":"GetTask","params":{"id":%q}}`, task.ID)
	assertReply(t, unpackTask(t, invokeRPC(t, router, "target", request)), "TASK_STATE_COMPLETED", "reply <&>")
	requireRPCError(t, invokeRPC(t, router, "caller", request), taskNotFound)
	requireRPCError(t, invokeRPC(t, router, "target", strings.Replace(request, "GetTask", "CancelTask", 1)), notCancelable)

	response = invokeRPC(t, router, "target", `{
		"jsonrpc":"2.0","id":"legacy","method":"message/send",
		"params":{"message":{"kind":"message","role":"user","parts":[{"kind":"text","text":"old"}],
		"metadata":{"callerName":"Legacy caller"}},"configuration":{"blocking":true}}}`)
	old := unpackTask(t, response)
	assertReply(t, old, stateCompleted, "reply <&>")
	if old.Kind != "task" || old.Artifacts[0].Parts[0].Kind != "text" || nextSubmission(t, runner).system.Caller != "Legacy caller" {
		t.Fatalf("unexpected 0.3 task: %+v", old)
	}
}

func TestInboundCancelAndWatcher(t *testing.T) {
	service, _, runner := newTestService(t)
	router := gin.New()
	service.Routes(router)
	release := make(chan struct{})
	runner.wait = func(ctx context.Context, _, _, id string) (run.Run, error) {
		select {
		case <-release:
			return run.Run{ID: id, Status: run.Succeeded, Output: "late reply"}, nil
		case <-ctx.Done():
			return run.Run{}, ctx.Err()
		}
	}
	stopped := make(chan string, 1)
	runner.stop = func(_ context.Context, owner, session, id string) error {
		stopped <- owner + "/" + session + "/" + id
		close(release)
		return nil
	}

	resp := invokeRPC(t, router, "target", `{
		"jsonrpc":"2.0","id":1,"method":"message/send",
		"params":{"message":{"parts":[{"kind":"text","text":"stop me"}]},"configuration":{"blocking":false}}}`)
	working := unpackTask(t, resp)
	if working.ID == "" || working.Status.State != stateWorking {
		t.Fatalf("expected working task, got %+v", working)
	}
	get := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tasks/get","params":{"id":%q}}`, working.ID)
	if task := unpackTask(t, invokeRPC(t, router, "target", get)); task.Status.State != stateWorking {
		t.Fatalf("expected working task before cancellation, got %+v", task)
	}
	cancel := strings.Replace(get, "tasks/get", "tasks/cancel", 1)
	if task := unpackTask(t, invokeRPC(t, router, "target", cancel)); task.Status.State != stateCanceled {
		t.Fatalf("expected canceled task, got %+v", task)
	}
	service.Wait()
	if stop := <-stopped; stop != account+"/session-b/run-"+working.ID {
		t.Fatalf("stopped the wrong run: %s", stop)
	}
	if task := unpackTask(t, invokeRPC(t, router, "target", get)); task.Status.State != stateCanceled || len(task.Artifacts) != 0 {
		t.Fatalf("watcher overwrote canceled task: %+v", task)
	}
}

func TestInboundWatcherAndFailures(t *testing.T) {
	service, _, runner := newTestService(t)
	runner.wait = func(_ context.Context, _, _, id string) (run.Run, error) {
		return run.Run{ID: id, Status: run.Failed}, nil
	}
	router := gin.New()
	service.Routes(router)

	body := `{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"parts":[{"text":"go"}]},
		"configuration":{"returnImmediately":true}}}`
	initial := invokeRPC(t, router, "target", body)
	var result sendResult
	if initial.Error != nil || json.Unmarshal(initial.Result, &result) != nil || result.Task == nil ||
		result.Task.Status.State != "TASK_STATE_WORKING" {
		t.Fatalf("expected working SendMessage result: %+v", initial)
	}
	service.Wait()
	get := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"GetTask","params":{"id":%q}}`, result.Task.ID)
	failed := unpackTask(t, invokeRPC(t, router, "target", get))
	if failed.Status.State != "TASK_STATE_FAILED" || failed.Status.Message == nil ||
		partText(failed.Status.Message.Parts) == "" {
		t.Fatalf("expected failed task after watcher: %+v", failed)
	}
}

func TestInboundRPCValidation(t *testing.T) {
	service, _, _ := newTestService(t)
	service.MaxHops = 2
	router := gin.New()
	service.Routes(router)
	for _, tc := range []struct {
		body string
		code int
	}{
		{`{`, invalidJSON},
		{`{"jsonrpc":"2.0","id":true,"method":"GetTask"}`, invalidRPC},
		{`{"jsonrpc":"1.0","id":1,"method":"GetTask"}`, invalidRPC},
		{`{"jsonrpc":"2.0","id":1,"method":"unknown"}`, noSuchMethod},
		{`{"jsonrpc":"2.0","id":1,"method":"GetTask","params":{}}`, invalidParam},
		{`{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"parts":[{"text":" "}]}}}`, invalidParam},
		{`{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"parts":[{"text":"hi"}],` +
			`"metadata":{"path":["target"]}}}}`, invalidParam},
		{`{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"parts":[{"text":"hi"}]},` +
			`"metadata":{"path":["one","two"]}}}`, invalidParam},
		{strings.Repeat(" ", requestBodyLimit+1), invalidRPC},
	} {
		requireRPCError(t, invokeRPC(t, router, "target", tc.body), tc.code)
	}
}

func TestDiscoveryAndLocalSendTools(t *testing.T) {
	service, store, runner := newTestService(t)
	setTestTarget(t, service, true)
	for _, peer := range []pinagent.A2APeer{
		{ID: "allowed", OwnerID: account, Endpoint: "https://remote.example/rpc", Enabled: true},
		{ID: "disabled-peer", OwnerID: account}, {ID: "other-peer", OwnerID: "other-account", Enabled: true},
	} {
		if _, err := store.CreateA2APeer(t.Context(), peer); err != nil {
			t.Fatal(err)
		}
	}
	tools := service.Tools(account, "caller")
	value, err := tools[0].Execute(t.Context(), nil)
	var targets []Target
	if err != nil || json.Unmarshal([]byte(value.Text), &targets) != nil || len(targets) != 2 ||
		targets[0].ID != "target" || targets[0].Kind != "agent" || !targets[0].Enabled ||
		targets[1].ID != "allowed" || targets[1].Kind != "peer" || !targets[1].Enabled {
		t.Fatalf("unexpected discovery: %s (%v)", value.Text, err)
	}
	runner.path = []string{"prior"}
	args := map[string]any{"target_kind": "agent", "target_id": "target", "text": "question <&>"}
	syncReply := executeSendTool(t, tools[1], args)
	if syncReply.State != "replied" || syncReply.Reply != "reply <&>" || syncReply.TaskID == "" {
		t.Fatalf("unexpected synchronous receipt: %+v", syncReply)
	}
	got := nextSubmission(t, runner)
	if got.session != "session-b" || got.body != "question <&>" || got.system.Caller != "Pin Agent Caller" ||
		got.system.CallerAgentID != "caller" || got.system.TaskID != syncReply.TaskID ||
		!slices.Equal(got.system.PathHops, []string{"prior", "caller"}) || !slices.Equal(got.options.Tools, []string{"read"}) {
		t.Fatalf("unexpected local send: %+v", got)
	}
	args["wait"] = false
	async := executeSendTool(t, tools[1], args)
	if async.State != "sent" || async.TaskID == "" {
		t.Fatalf("unexpected asynchronous receipt: %+v", async)
	}
	delivery := nextSubmission(t, runner)
	reply := nextSubmission(t, runner)
	if delivery.session != "session-b" || reply.session != "session-a" || reply.system.Kind != "a2a" ||
		reply.system.Caller != "Target" || reply.system.CallerAgentID != "target" ||
		reply.system.TaskID != async.TaskID || reply.body != "reply <&>" {
		t.Fatalf("unexpected local callback: %+v", reply)
	}
	service.Wait()
	record, err := store.GetA2ATask(t.Context(), account, async.ID)
	if err != nil || record.State != stateCompleted || record.Direction != "outbound" || record.ReplyText != reply.body {
		t.Fatalf("unexpected outbound record: %+v (%v)", record, err)
	}
}

func TestDiscoverToolRejectsPluginDisabledAfterToolCreation(t *testing.T) {
	service, _, _ := newTestService(t)
	discover := service.Tools(account, "caller")[0]
	agents := service.Agents.(agentMemory)
	for i := range agents.agents {
		if agents.agents[i].ID == "caller" {
			agents.agents[i].EnabledPlugins = nil
		}
	}
	if _, err := discover.Execute(t.Context(), nil); !errors.Is(err, pinagent.ErrDisabled) {
		t.Fatalf("discover with A2A disabled: %v", err)
	}
}

func TestRejectLoopsAndDisabledAgents(t *testing.T) {
	service, _, runner := newTestService(t)
	setTestTarget(t, service, true)
	for _, tc := range []struct {
		caller string
		target string
		path   []string
		err    error
	}{
		{"caller", "caller", nil, pinagent.ErrLoopDetected},
		{"caller", "target", []string{"target"}, pinagent.ErrLoopDetected},
		{"caller", "target", []string{"a", "b", "c", "d", "e", "f"}, pinagent.ErrLoopDetected},
		{"disabled", "target", nil, pinagent.ErrDisabled},
		{"caller", "disabled", nil, pinagent.ErrDisabled},
		{"caller", "other", nil, pinagent.ErrNotFound},
	} {
		runner.path = tc.path
		_, err := service.Send(t.Context(), account, tc.caller, SendRequest{TargetKind: "agent", TargetID: tc.target, Text: "ping"})
		if !errors.Is(err, tc.err) {
			t.Fatalf("%s to %s with path %v: got %v, want %v", tc.caller, tc.target, tc.path, err, tc.err)
		}
	}
	if len(runner.submitted) != 0 {
		t.Fatal("rejected sends submitted turns")
	}
	runner.path = []string{"a", "b", "c", "d", "e"}
	receipt, err := service.Send(t.Context(), account, "caller", SendRequest{
		TargetKind: "agent", TargetID: "target", Text: "within boundary", Wait: true,
	})
	if err != nil || receipt.State != "replied" || len(nextSubmission(t, runner).system.PathHops) != defaultMaxHops {
		t.Fatalf("send on the hop boundary: %+v (%v)", receipt, err)
	}
}

func postRPC(handler http.Handler, agent, token, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, agentPath+agent+rpcPath, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func invokeRPC(t *testing.T, handler http.Handler, agent, body string) rpcResponse {
	t.Helper()
	res := postRPC(handler, agent, bearer, body)
	var response rpcResponse
	if res.Code != http.StatusOK || res.Header().Get("Cache-Control") != "private, no-store" ||
		json.Unmarshal(res.Body.Bytes(), &response) != nil || response.JSONRPC != rpcVersion {
		t.Fatalf("invalid JSON-RPC response: %d %s", res.Code, res.Body)
	}
	return response
}

func unpackTask(t *testing.T, response rpcResponse) wireTask {
	t.Helper()
	var task wireTask
	if response.Error != nil || json.Unmarshal(response.Result, &task) != nil || task.ID == "" {
		t.Fatalf("expected task: %s (%+v)", response.Result, response.Error)
	}
	return task
}

func assertReply(t *testing.T, task wireTask, state, reply string) {
	t.Helper()
	if task.ID == "" || task.ContextID == "" || task.Status.State != state ||
		len(task.Artifacts) != 1 || partText(task.Artifacts[0].Parts) != reply {
		t.Fatalf("expected %s task with reply %q, got %+v", state, reply, task)
	}
}

func requireRPCError(t *testing.T, response rpcResponse, code int) {
	t.Helper()
	if response.Error == nil || response.Error.Code != code || response.Result != nil {
		t.Fatalf("expected JSON-RPC error %d, got %+v", code, response)
	}
}

func executeSendTool(t *testing.T, tool run.Tool, args map[string]any) SendReceipt {
	t.Helper()
	result, err := tool.Execute(t.Context(), args)
	var receipt SendReceipt
	if err != nil || json.Unmarshal([]byte(result.Text), &receipt) != nil {
		t.Fatalf("send tool result: %s (%v)", result.Text, err)
	}
	return receipt
}

var _ TurnRunner = (*runnerStub)(nil)
var _ AgentByTokenLookup = agentMemory{}
var _ pinagent.TaskStore = (*memory)(nil)
var _ pinagent.PeerStore = (*memory)(nil)

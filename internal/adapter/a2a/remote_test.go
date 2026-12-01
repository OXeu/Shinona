package a2a

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
	"github.com/OXeu/shinona/internal/pinagent"
)

func TestFetchModernAndLegacyCards(t *testing.T) {
	service, _, _ := newTestService(t)
	server := newRemoteTestServer(t, service, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+bearer ||
			r.Header.Get("Accept") != "application/json" {
			t.Errorf("unexpected Agent Card HTTP request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/cards/current.json":
			writeJSON(t, w, json.RawMessage(`{"name":"Modern","description":"Example","supportedInterfaces":[
				{"url":"/rest","protocolBinding":"HTTP+JSON","protocolVersion":"1.0"},
				{"url":"/legacy-rpc","protocolBinding":"JSONRPC","protocolVersion":"0.3"},
				{"url":"../rpc/current","protocolBinding":"JSONRPC","protocolVersion":"1.0"}]}`))
		case "/cards/legacy.json":
			writeJSON(t, w, json.RawMessage(`{"name":"Legacy","url":"rpc","protocolVersion":"0.3",
				"capabilities":{"streaming":true},"skills":[{"id":"chat","name":"Chat","description":"Chat with me","tags":["chat"]}]}`))
		case "/cards/additional.json":
			writeJSON(t, w, json.RawMessage(`{"name":"Multi","url":"/rest","preferredTransport":"HTTP+JSON",
				"additionalInterfaces":[{"url":"/jsonrpc","transport":"JSONRPC"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	for _, tc := range []struct {
		path     string
		name     string
		endpoint string
	}{
		{"/cards/current.json", "Modern", "/rpc/current"},
		{"/cards/legacy.json", "Legacy", "/cards/rpc"},
		{"/cards/additional.json", "Multi", "/jsonrpc"},
	} {
		card, endpoint, err := service.FetchAgentCard(t.Context(), server.url+tc.path, bearer)
		if err != nil || card.Name != tc.name || endpoint != server.url+tc.endpoint {
			t.Fatalf("fetch %s: %+v %q (%v)", tc.path, card, endpoint, err)
		}
		if tc.name == "Legacy" && (!card.Capabilities.Streaming || len(card.Skills) != 1 || card.Skills[0].ID != "chat") {
			t.Fatalf("incomplete legacy Agent Card: %+v", card)
		}
	}
}

func TestAgentCardHTTPPolicy(t *testing.T) {
	service, _, _ := newTestService(t)
	var redirectHits atomic.Int32
	server := newRemoteTestServer(t, service, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/target", http.StatusFound)
		case "/target":
			redirectHits.Add(1)
			writeJSON(t, w, AgentCard{URL: "/rpc"})
		case "/oversized":
			if _, err := io.WriteString(w, strings.Repeat("x", cardBodyLimit+1)); err != nil {
				t.Errorf("write oversized Agent Card: %v", err)
			}
		case "/unsupported":
			writeJSON(t, w, AgentCard{URL: "file:///etc/hosts"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	service.HTTPClient = server.client
	for _, path := range []string{"/redirect", "/oversized", "/unsupported"} {
		if _, _, err := service.FetchAgentCard(t.Context(), server.url+path, bearer); err == nil {
			t.Fatalf("accepted invalid discovery response at %s", path)
		}
	}
	if hits := redirectHits.Load(); hits != 0 {
		t.Fatalf("followed a credentialed Agent Card redirect (%d requests)", hits)
	}
	service.AllowPrivateEndpoints = false
	if _, _, err := service.FetchAgentCard(t.Context(), server.url+"/target", ""); !errors.Is(err, httpclient.ErrPrivateEndpoint) {
		t.Fatalf("private Agent Card URL: %v", err)
	}
	for _, endpoint := range []string{"http://127.0.0.1/rpc", "//localhost/rpc"} {
		service.HTTPClient = &http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(fmt.Sprintf(`{"url":%q}`, endpoint))),
			}, nil
		})}
		if _, _, err := service.FetchAgentCard(t.Context(), "https://example.com/card", ""); !errors.Is(err, httpclient.ErrPrivateEndpoint) {
			t.Fatalf("private discovered endpoint %q: %v", endpoint, err)
		}
	}
}

func TestPrivateEndpointsAllowedByDefaultClientWhenEnabled(t *testing.T) {
	service := &Service{AllowPrivateEndpoints: true}
	// Port zero avoids relying on a reachable private service.
	const endpoint = "http://192.168.0.1:0/card"
	target, err := service.endpointURL(endpoint)
	if err != nil {
		t.Fatalf("private Agent Card URL: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	client := service.client()
	response, err := client.Do(request)
	if err == nil {
		_ = response.Body.Close()
	}
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		// If TCP sockets are blocked, run the transport's dial guard on the
		// same address as a Unix socket name. No listener is needed.
		roundTripper := client.Transport
		if roundTripper == nil {
			roundTripper = http.DefaultTransport
		}
		transport, ok := roundTripper.(*http.Transport)
		if !ok || transport.DialContext == nil {
			t.Fatal("cannot exercise the default A2A dial guard without TCP")
		}
		conn, dialErr := transport.DialContext(ctx, "unix", target.Host)
		if conn != nil {
			_ = conn.Close()
		}
		// A denied connect still shows that the dialer reached the syscall after applying its policy.
		var syscallErr *os.SyscallError
		connectDenied := errors.As(dialErr, &syscallErr) && syscallErr.Syscall == "connect" && errors.Is(syscallErr, os.ErrPermission)
		if dialErr != nil && !errors.Is(dialErr, os.ErrNotExist) && !errors.Is(dialErr, httpclient.ErrPrivateEndpoint) && !connectDenied {
			t.Fatalf("unexpected error probing the dial guard: %v", dialErr)
		}
		err = dialErr
	}
	if errors.Is(err, httpclient.ErrPrivateEndpoint) {
		t.Fatalf("default A2A client rejected a private endpoint with AllowPrivateEndpoints enabled: %v", err)
	}
}

func TestPeerManagement(t *testing.T) {
	service, _, _ := newTestService(t)
	var revision atomic.Int32
	server := newRemoteTestServer(t, service, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+bearer {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writeJSON(t, w, AgentCard{
			Name: "From card", Description: fmt.Sprintf("revision %d", revision.Load()), URL: "/rpc",
		})
	}))

	peer, err := service.AddPeerFromCardURL(t.Context(), account, server.url, bearer, "Custom name")
	if err != nil || peer.ID == "" || peer.Name != "Custom name" || !peer.Enabled || !peer.HasAuthToken ||
		peer.Endpoint != server.url+"/rpc" || peer.Description != "revision 0" {
		t.Fatalf("new peer: %+v (%v)", peer, err)
	}
	revision.Add(1)
	peer, err = service.RefreshPeer(t.Context(), account, peer.ID)
	if err != nil || peer.Name != "Custom name" || peer.Description != "revision 1" {
		t.Fatalf("refreshed peer: %+v (%v)", peer, err)
	}
	name, enabled, wrong := "Renamed", false, "wrong-token"
	if _, err := service.UpdatePeer(t.Context(), account, peer.ID, &name, &enabled, &wrong, true); err == nil {
		t.Fatal("refresh with invalid new credentials succeeded")
	}
	peers, err := service.ListPeers(t.Context(), account)
	if err != nil || len(peers) != 1 || peers[0].Name != "Custom name" || peers[0].AuthToken != bearer ||
		!peers[0].Enabled || peers[0].LastError == "" {
		t.Fatalf("failed refresh changed working peer settings: %+v (%v)", peers, err)
	}
	peer, err = service.UpdatePeer(t.Context(), account, peer.ID, &name, &enabled, nil, false)
	if err != nil || peer.Name != name || peer.Enabled {
		t.Fatalf("updated peer: %+v (%v)", peer, err)
	}
	if err := service.DeletePeer(t.Context(), "other-account", peer.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-account delete: %v", err)
	}
	if err := service.DeletePeer(t.Context(), account, peer.ID); err != nil {
		t.Fatal(err)
	}
	peers, err = service.ListPeers(t.Context(), account)
	if err != nil || len(peers) != 0 {
		t.Fatalf("peer list after deletion: %+v (%v)", peers, err)
	}
}

func TestSendExternalPeerWithLegacyFallbackAndPolling(t *testing.T) {
	service, store, runner := newTestService(t)
	var modern, old, polled atomic.Int32
	server := newRemoteTestServer(t, service, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+bearer {
			t.Error("registered peer request omitted Bearer credential")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/card" {
			writeJSON(t, w, AgentCard{Name: "Legacy Peer", URL: "/rpc"})
			return
		}
		req := decodeRemoteRequest(t, r)
		switch req.Method {
		case "SendMessage":
			modern.Add(1)
			verifyOutboundMessage(t, req, r, false, false)
			writeJSON(t, w, rpcResponse{JSONRPC: rpcVersion, ID: req.ID, Error: &rpcError{Code: noSuchMethod}})
		case "message/send":
			old.Add(1)
			verifyOutboundMessage(t, req, r, false, true)
			replyRemote(t, w, req, wireTask{Kind: "task", ID: "remote-task", Status: wireStatus{State: stateWorking}})
		case "tasks/get":
			polled.Add(1)
			var params taskParams
			if json.Unmarshal(req.Params, &params) != nil || params.ID != "remote-task" || r.Header.Get(a2aVersion) != legacy {
				t.Errorf("unexpected legacy poll: %+v", req)
			}
			replyRemote(t, w, req, wireTask{
				Kind: "task", ID: "remote-task", Status: wireStatus{State: stateCompleted},
				Artifacts: []wireArtifact{{Parts: []wirePart{{Kind: "text", Text: "peer reply"}}}},
			})
		default:
			t.Errorf("unexpected method %q", req.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))

	peer, err := service.AddPeerFromCardURL(t.Context(), account, server.url+"/card", bearer, "")
	if err != nil {
		t.Fatal(err)
	}
	receipt := executeSendTool(t, service.Tools(account, "caller")[1], map[string]any{
		"target_kind": "peer", "target_id": peer.ID, "text": "ping", "wait": false,
	})
	if receipt.State != "sent" || receipt.TaskID != "remote-task" {
		t.Fatalf("unexpected peer receipt: %+v", receipt)
	}
	callback := nextSubmission(t, runner)
	if callback.session != "session-a" || callback.body != "peer reply" || callback.system.Caller != "Legacy Peer" ||
		callback.system.TaskID != receipt.ID || callback.system.Kind != "a2a" {
		t.Fatalf("unexpected peer callback: %+v", callback)
	}
	service.Wait()
	task, err := store.GetA2ATask(t.Context(), account, receipt.ID)
	if err != nil || task.State != stateCompleted || task.RemoteTaskID != "remote-task" ||
		modern.Load() != 1 || old.Load() != 1 || polled.Load() != 1 {
		t.Fatalf("unexpected legacy requests or task: %+v (%v), calls %d %d %d", task, err, modern.Load(), old.Load(), polled.Load())
	}
}

func TestSendToDirectCardURL(t *testing.T) {
	service, _, _ := newTestService(t)
	var polled atomic.Int32
	server := newRemoteTestServer(t, service, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("direct URL request unexpectedly sent authorization")
		}
		if r.Method == http.MethodGet {
			writeJSON(t, w, AgentCard{Name: "Direct", SupportedInterfaces: []AgentInterface{{
				URL: "/rpc", ProtocolBinding: jsonRPC, ProtocolVersion: current,
			}}})
			return
		}
		req := decodeRemoteRequest(t, r)
		switch req.Method {
		case "SendMessage":
			verifyOutboundMessage(t, req, r, true, false)
			var params sendParams
			if json.Unmarshal(req.Params, &params) != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			switch partText(params.Message.Parts) {
			case "immediate":
				replyRemote(t, w, req, sendResult{Message: &wireMessage{Parts: []wirePart{{Text: "direct reply"}}}})
			case "poll":
				replyRemote(t, w, req, sendResult{Task: &wireTask{ID: "modern-task", Status: wireStatus{State: "TASK_STATE_WORKING"}}})
			default:
				t.Errorf("unexpected direct card message: %+v", params)
				w.WriteHeader(http.StatusBadRequest)
			}
		case "GetTask":
			polled.Add(1)
			replyRemote(t, w, req, wireTask{
				ID: "modern-task", Status: wireStatus{
					State: "TASK_STATE_COMPLETED", Message: &wireMessage{Parts: []wirePart{{Text: "polled reply"}}},
				},
			})
		default:
			t.Errorf("unexpected direct card method %q", req.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))

	for _, tc := range []struct {
		text   string
		reply  string
		taskID string
	}{
		{"immediate", "direct reply", ""},
		{"poll", "polled reply", "modern-task"},
	} {
		receipt := executeSendTool(t, service.Tools(account, "caller")[1], map[string]any{
			"target_kind": "card_url", "card_url": server.url + "/card", "text": tc.text,
		})
		if receipt.State != "replied" || receipt.Reply != tc.reply || receipt.TaskID != tc.taskID {
			t.Fatalf("unexpected direct card receipt: %+v", receipt)
		}
	}
	if polled.Load() != 1 {
		t.Fatalf("expected one modern GetTask request, got %d", polled.Load())
	}
}

func verifyOutboundMessage(t *testing.T, req rpcRequest, r *http.Request, wait, old bool) {
	t.Helper()
	var params sendParams
	if json.Unmarshal(req.Params, &params) != nil || params.Message.Metadata == nil ||
		params.Message.Metadata.CallerAgentID != "caller" || params.Message.Metadata.CallerName != "Pin Agent Caller" ||
		len(params.Message.Metadata.Path) != 1 || params.Message.Metadata.Path[0] != "caller" ||
		params.Message.MessageID == "" || len(params.Message.Parts) != 1 || params.Configuration.nonblocking() == wait {
		t.Errorf("invalid outbound message: %+v", params)
		return
	}
	if old {
		if params.Message.Role != "user" || params.Message.Kind != "message" || params.Message.Parts[0].Kind != "text" ||
			params.Configuration.Blocking == nil || params.Configuration.ReturnImmediately != nil || r.Header.Get(a2aVersion) != legacy {
			t.Errorf("invalid legacy message: %+v", params)
		}
	} else if params.Message.Role != "ROLE_USER" || params.Message.Kind != "" || params.Message.Parts[0].Kind != "" ||
		params.Configuration.ReturnImmediately == nil || params.Configuration.Blocking != nil || r.Header.Get(a2aVersion) != current {
		t.Errorf("invalid modern message: %+v", params)
	}
}

func decodeRemoteRequest(t *testing.T, r *http.Request) rpcRequest {
	t.Helper()
	var req rpcRequest
	if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" ||
		json.NewDecoder(r.Body).Decode(&req) != nil || req.JSONRPC != rpcVersion || len(req.ID) == 0 {
		t.Errorf("invalid outbound JSON-RPC request: %s %s", r.Method, r.URL.Path)
	}
	return req
}

func replyRemote(t *testing.T, w http.ResponseWriter, req rpcRequest, result any) {
	t.Helper()
	body, err := json.Marshal(result)
	if err != nil {
		t.Errorf("marshal remote result: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	writeJSON(t, w, rpcResponse{JSONRPC: rpcVersion, ID: req.ID, Result: body})
}

func writeJSON(t *testing.T, w http.ResponseWriter, result any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(result); err != nil {
		t.Errorf("write JSON: %v", err)
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

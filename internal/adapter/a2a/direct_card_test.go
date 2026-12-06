package a2a

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
)

func TestSendToDirectCardURL(t *testing.T) {
	service, _, _ := newTestService(t)
	service.AllowPrivateEndpoints = false
	service.AllowPrivateForOwner = func(_ context.Context, owner string) bool { return owner == account }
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

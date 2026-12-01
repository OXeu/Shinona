package a2a

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/run"
)

func TestLifetimeLeavesOutboundTaskForRecovery(t *testing.T) {
	service, store, runner := newTestService(t)
	setTestTarget(t, service, true)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	service.Lifetime = ctx
	runner.wait = func(ctx context.Context, _, _, _ string) (run.Run, error) {
		<-ctx.Done()
		return run.Run{}, ctx.Err()
	}
	receipt, err := service.Send(t.Context(), account, "caller", SendRequest{
		TargetKind: "agent", TargetID: "target", Text: "await shutdown",
	})
	if err != nil || receipt.State != "sent" {
		t.Fatalf("unexpected async receipt: %+v (%v)", receipt, err)
	}
	cancel()
	done := make(chan struct{})
	go func() {
		service.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watcher survived service shutdown")
	}
	task, err := store.GetA2ATask(t.Context(), account, receipt.ID)
	if err != nil || task.State != stateWorking || task.ErrorText != "" || len(runner.submitted) != 1 {
		t.Fatalf("unexpected shutdown state: %+v (%v), submissions %d", task, err, len(runner.submitted))
	}
	restarted, _, resumed := newTestService(t)
	restarted.Tasks = store
	if err := restarted.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if callback := nextSubmission(t, resumed); callback.system.TaskID != task.ID || callback.body != "reply <&>" {
		t.Fatalf("unexpected callback after restart: %+v", callback)
	}
}

func TestRemoteRPCResponseLimit(t *testing.T) {
	service, _, _ := newTestService(t)
	target := newRemoteTestServer(t, service, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(t, w, AgentCard{URL: "/rpc"})
			return
		}
		_, err := io.WriteString(w, strings.Repeat("x", rpcBodyLimit+1))
		if err != nil && !errors.Is(err, io.ErrClosedPipe) {
			t.Logf("HTTP connection closed before sending the whole oversized response: %v", err)
		}
	}))
	receipt, err := service.Send(t.Context(), account, "caller", SendRequest{
		TargetKind: "card_url", CardURL: target.url + "/card", Text: "send", Wait: true,
	})
	if err != nil || receipt.State != "failed" || !strings.Contains(receipt.Error, fmt.Sprintf("exceeds %d bytes", rpcBodyLimit)) {
		t.Fatalf("expected size limit failure: %+v (%v)", receipt, err)
	}
}

func TestAdapterToAdapterSend(t *testing.T) {
	sender, _, _ := newTestService(t)
	receiver, receivedTasks, receiverRunner := newTestService(t)
	receiver.AgentLookup = receiver.Agents.(AgentByTokenLookup)
	var origin atomic.Pointer[string]
	receiver.Origin = func() string { return *origin.Load() }
	router := gin.New()
	receiver.Routes(router)
	target := newRemoteTestServer(t, sender, router)
	origin.Store(&target.url)

	card, _ := receiver.AccessURLs("target")
	peer, err := sender.AddPeerFromCardURL(t.Context(), account, card, bearer, "")
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := sender.Send(t.Context(), account, "caller", SendRequest{
		TargetKind: "peer", TargetID: peer.ID, Text: "adapter to adapter", Wait: true,
	})
	if err != nil || receipt.State != "replied" || receipt.Reply != "reply <&>" || receipt.TaskID == "" {
		t.Fatalf("unexpected end-to-end receipt: %+v (%v)", receipt, err)
	}
	submitted := nextSubmission(t, receiverRunner)
	task, err := receivedTasks.GetA2ATask(t.Context(), account, receipt.TaskID)
	if err != nil || task.State != stateCompleted || task.ID != submitted.system.TaskID ||
		submitted.body != "adapter to adapter" || submitted.system.CallerAgentID != "caller" {
		t.Fatalf("unexpected end-to-end submission: %+v, task %+v (%v)", submitted, task, err)
	}
}

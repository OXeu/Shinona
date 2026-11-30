package sqlstore_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/OXeu/shinona/internal/adapter/demo"
	"github.com/OXeu/shinona/internal/adapter/pigo"
	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

type resumeModelTransport func(*http.Request) (*http.Response, error)

func (f resumeModelTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestWorkerResumesPiTurnOnAnotherInstanceAfterShutdown(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	db := openComposerRepository(t, ctx)
	peer, err := sqlstore.Open(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = peer.Close() }()

	started := make(chan struct{})
	var requests atomic.Int32
	client := &http.Client{Transport: resumeModelTransport(func(request *http.Request) (*http.Response, error) {
		defer request.Body.Close()
		body, err := io.ReadAll(request.Body)
		if err != nil {
			return nil, err
		}
		count := requests.Add(1)
		if count > 1 && !strings.Contains(string(body), `"tool_call_id":"view"`) {
			t.Error("resumed model request lost the checkpointed tool result")
		}
		reply := `{"choices":[{"message":{"content":"Recovered."},"finish_reason":"stop"}]}`
		switch count {
		case 1:
			reply = `{"choices":[{"message":{"tool_calls":[{"id":"view","type":"function","function":
				{"name":"render_ui","arguments":"{\"source\":\"export default view\",\"summary\":\"Durable view\"}"}}]},
				"finish_reason":"tool_calls"}]}`
		case 2:
			close(started)
			<-request.Context().Done()
			return nil, request.Context().Err()
		}
		return &http.Response{
			StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(reply)),
		}, nil
	})}
	endpoint, err := pigo.NewEndpoint("https://models.example.test/v1", "fixture", client)
	if err != nil {
		t.Fatal(err)
	}
	resolve := func(context.Context, string, string) (run.Target, error) {
		return run.Target{Name: "demo", Provider: demo.Provider{},
			ResolveAgent: func(context.Context, string) (run.Agent, error) { return pigo.New(endpoint, "fixture", nil), nil }}, nil
	}
	limits := run.DefaultWorkspaceTimeouts()
	service := run.NewService(db.RunStores(), resolve, uuid.NewString, &run.Controls{}, nil, limits)
	session, err := service.CreateSession(ctx, "owner", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetPolicy(ctx, "owner", sandbox.Shared); err != nil {
		t.Fatal(err)
	}
	item, err := service.Submit(ctx, "owner", session.ID, "Render a durable view.", run.Payload{Options: run.Options{ArrowJS: true}}, false)
	if err != nil {
		t.Fatal(err)
	}

	startWorker := func(database *sqlstore.Database) func() {
		workerCtx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			run.NewWorker(database.Conversations, database.Projects, resolve,
				slog.New(slog.DiscardHandler), &run.Controls{}, 1, limits).Serve(workerCtx)
		}()
		return func() {
			stop()
			<-done
		}
	}
	stopFirst := startWorker(db)
	defer stopFirst()
	select {
	case <-started:
		stopFirst()
	case <-ctx.Done():
		t.Fatal("first worker never started the second model request")
	}
	eligible, err := peer.Conversations.NextEligibleRun(ctx, "owner", session.ID)
	if err != nil || eligible == nil || eligible.ID != item.ID || eligible.Status != run.Running || len(eligible.AgentMessages) == 0 {
		t.Fatalf("shutdown did not leave the turn claimable with its checkpoint: %+v, %v", eligible, err)
	}
	stopPeer := startWorker(peer)
	defer stopPeer()
	page := awaitTurn(t, ctx, service, session.ID, item.ID, run.Succeeded)
	turn := page.Turns[0]
	if turn.Output != "Recovered." || requests.Load() != 3 ||
		len(turn.Parts) != 1 || turn.Parts[0].Kind != "ui" || turn.Parts[0].Text != "Durable view" {
		t.Fatalf("resumed turn = %+v, model requests = %d", turn, requests.Load())
	}
}

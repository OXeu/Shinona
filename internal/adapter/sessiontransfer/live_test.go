package sessiontransfer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"google.golang.org/protobuf/proto"

	"github.com/OXeu/shinona/internal/adapter/demo"
	"github.com/OXeu/shinona/internal/adapter/sessiontransfer/sessionpb"
	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

type stagedAgent struct {
	steps chan func(run.Input)
	done  chan struct{}
}

type timingLogs chan string

type watchSessionFunc func(context.Context, string, string) (*run.SessionWatch, error)

type fullHistoryLimitReader struct{ Reader }

func (r fullHistoryLimitReader) TranscriptUpdate(ctx context.Context, owner, id string, window run.LiveTranscriptWindow, known map[string]run.TurnVersion) (*run.TranscriptUpdate, error) {
	if window == run.LiveFullHistory {
		return nil, run.ErrTranscriptExportLimit
	}
	return r.Reader.TranscriptUpdate(ctx, owner, id, window, known)
}

func TestLiveMessageEncoderRejectsOversizedResponse(t *testing.T) {
	turn := &sessionpb.Turn{Output: strings.Repeat("x", 1<<20)}
	message := &sessionpb.LiveMessage{Item: &sessionpb.LiveMessage_Sync{Sync: &sessionpb.LiveSync{
		ChangedTurns: slices.Repeat([]*sessionpb.Turn{turn}, 64),
	}}}
	if body, err := encodeProtobuf(t.Context(), message); !errors.Is(err, errLiveMessageTooLarge) || len(body) != 0 {
		t.Fatalf("encoder did not reject the oversized live message: %d bytes, %v", len(body), err)
	}
}

func (f watchSessionFunc) WatchSession(ctx context.Context, owner, id string) (*run.SessionWatch, error) {
	return f(ctx, owner, id)
}

func (logs timingLogs) Write(data []byte) (int, error) {
	logs <- string(data)
	return len(data), nil
}

func (a stagedAgent) Run(ctx context.Context, input run.Input, _ sandbox.Workspace) (run.Result, error) {
	input.ReportParts(0, []run.TurnPart{{Kind: "text", Text: "initial text"}})
	for {
		select {
		case step := <-a.steps:
			step(input)
		case <-a.done:
			return run.Result{Output: "Final reply."}, nil
		case <-ctx.Done():
			return run.Result{}, ctx.Err()
		}
	}
}

func TestLiveCancelsSubscriptionSetupOnDisconnect(t *testing.T) {
	for _, reason := range []string{"client_disconnect", "server_shutdown"} {
		t.Run(reason, func(t *testing.T) {
			deadline, cancelDeadline := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancelDeadline()
			lifetime, shutdown := context.WithCancel(t.Context())
			defer shutdown()
			watching, served := make(chan struct{}), make(chan struct{})
			canceled := make(chan error, 1)
			const origin = "https://shinona.example"
			watch := watchSessionFunc(func(ctx context.Context, _, _ string) (*run.SessionWatch, error) {
				close(watching)
				<-ctx.Done()
				canceled <- ctx.Err()
				return nil, ctx.Err()
			})
			live := New(nil, slog.New(slog.DiscardHandler)).Live(lifetime, origin, nil, watch)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(served)
				ctx := auth.WithUser(r.Context(), auth.User{ID: "owner"})
				live.ServeHTTP(w, r.WithContext(ctx))
			}))
			defer server.Close()
			socket, response, err := websocket.DefaultDialer.DialContext(deadline,
				"ws"+strings.TrimPrefix(server.URL, "http"), http.Header{"Origin": {origin}})
			if response != nil {
				_ = response.Body.Close()
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = socket.Close() }()
			body, err := proto.Marshal(&sessionpb.LiveRequest{SessionId: "session"})
			if err != nil {
				t.Fatal(err)
			}
			if err := socket.WriteMessage(websocket.BinaryMessage, body); err != nil {
				t.Fatal(err)
			}
			select {
			case <-watching:
			case <-deadline.Done():
				t.Fatal("the request did not reach subscription setup")
			}
			if reason == "client_disconnect" {
				if err := socket.Close(); err != nil {
					t.Fatal(err)
				}
			} else {
				shutdown()
			}
			select {
			case err := <-canceled:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("subscription setup returned the wrong cancellation error: %v", err)
				}
			case <-deadline.Done():
				t.Fatal("the disconnect left subscription setup blocked")
			}
			select {
			case <-served:
			case <-deadline.Done():
				t.Fatal("the live handler did not exit after cancellation")
			}
		})
	}
}

func TestLiveSubscriptionStreamsDeltasAndReconcilesAfterReconnect(t *testing.T) {
	t.Run("isolated", func(t *testing.T) {
		testLiveSubscription(t, dbtest.DSNNamed(t, "live"))
	})
	t.Run("memory", func(t *testing.T) {
		dbtest.SkipUnlessSQLite(t, "in-memory storage is SQLite specific")
		testLiveSubscription(t, ":memory:")
	})
}

func testLiveSubscription(t *testing.T, filename string) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	repo, err := sqlstore.Open(ctx, filename)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	const owner = "owner"
	if _, err := repo.Accounts.OAuthUser(ctx, auth.Identity{Issuer: "https://fixture.example.test", Subject: owner, Email: "owner@example.test"}, owner); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	agent := stagedAgent{steps: make(chan func(run.Input), 4), done: make(chan struct{})}
	resolve := func(context.Context, string, string) (run.Target, error) {
		return run.Target{Name: "demo", Provider: demo.Provider{}, ResolveAgent: func(context.Context, string) (run.Agent, error) { return agent, nil }}, nil
	}
	controls := &run.Controls{}
	service := run.NewService(repo.RunStores(), resolve, uuid.NewString, controls, nil, run.DefaultWorkspaceTimeouts())
	entry, err := service.CreateSession(ctx, owner, "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	const earlier = 4
	var known []*sessionpb.TurnVersion
	for sequence := 1; sequence <= run.TranscriptPageSize+earlier; sequence++ {
		id := fmt.Sprintf("earlier-%d", sequence)
		if _, err := repo.Conversations.Enqueue(ctx, run.Run{
			ID: id, OwnerID: owner, SessionID: entry.ID, Policy: sandbox.Fresh, Prompt: "Prior turn",
			Status: run.Queued, CreatedAt: now, UpdatedAt: now,
		}, "Prior", false); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.Conversations.ClaimNext(ctx, now); err != nil {
			t.Fatal(err)
		}
		if err := repo.Conversations.Complete(ctx, id, run.Completion{
			Result: run.Result{Output: "Prior reply."}, Status: run.Succeeded, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
		if sequence > earlier {
			known = append(known, &sessionpb.TurnVersion{Id: id, UpdatedAt: now.Format(time.RFC3339Nano), Status: string(run.Succeeded)})
		}
	}
	logs := make(timingLogs, 32)
	handler := New(fullHistoryLimitReader{service}, slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	var revoked atomic.Bool
	const origin = "https://shinona.example"
	live := handler.live(ctx, origin, func(r *http.Request) (*auth.User, error) {
		if r.Header.Get("X-Test-Cookie") == "revocable" && revoked.Load() {
			return nil, nil
		}
		return &auth.User{ID: r.Header.Get("X-Test-Owner")}, nil
	}, service, 500*time.Millisecond)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := auth.User{ID: r.Header.Get("X-Test-Owner")}
		live.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), user)))
	}))
	defer server.Close()

	dial := func(account, token string, paged *bool) *websocket.Conn {
		t.Helper()
		header := http.Header{"Origin": {origin}, "X-Test-Owner": {account}, "X-Test-Cookie": {token}}
		url := "ws" + strings.TrimPrefix(server.URL, "http")
		conn, response, err := (&websocket.Dialer{EnableCompression: true}).Dial(url, header)
		if response != nil {
			defer func() { _ = response.Body.Close() }()
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		payload, err := proto.Marshal(&sessionpb.LiveRequest{
			SessionId: entry.ID, KnownTurns: known, Paged: paged, IncludeEarlierTurn: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.WriteMessage(websocket.BinaryMessage, payload); err != nil {
			t.Fatal(err)
		}
		return conn
	}
	waitFor := func(conn *websocket.Conn, seq *uint32, match func(*sessionpb.LiveMessage) bool) *sessionpb.LiveMessage {
		t.Helper()
		for {
			kind, raw, err := conn.ReadMessage()
			if err != nil || kind != websocket.BinaryMessage {
				for len(logs) > 0 {
					t.Log(strings.TrimSpace(<-logs))
				}
				t.Fatalf("read live protobuf: %v (kind %d)", err, kind)
			}
			var message sessionpb.LiveMessage
			if err := proto.Unmarshal(raw, &message); err != nil {
				t.Fatal(err)
			}
			*seq++
			if message.Sequence != *seq {
				t.Fatalf("got sequence %d, want %d", message.Sequence, *seq)
			}
			if match(&message) {
				return &message
			}
		}
	}

	foreign := dial("other", "", nil)
	if _, _, err := foreign.ReadMessage(); !websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
		t.Fatalf("cross-account subscription: %v", err)
	}
	legacy := dial(owner, "", new(false))
	_, _, err = legacy.ReadMessage()
	if closed, ok := errors.AsType[*websocket.CloseError](err); !ok || closed.Code != websocket.CloseMessageTooBig ||
		!strings.Contains(closed.Text, "paged subscription") {
		t.Fatalf("legacy subscription did not report its size limit and recovery: %v", err)
	}
	conn := dial(owner, "", nil)
	var seq uint32
	start := waitFor(conn, &seq, func(msg *sessionpb.LiveMessage) bool { return msg.GetSync() != nil }).GetSync()
	if len(start.TurnIds) != run.TranscriptPageSize || len(start.ChangedTurns) != 0 || start.NextBeforeSequence != earlier+1 {
		t.Fatalf("unexpected paged initial reconciliation: %v", start)
	}
	current, err := service.Submit(ctx, owner, entry.ID, "Now stream.", run.Payload{}, false)
	if err != nil {
		t.Fatal(err)
	}
	// Observe the queue change before starting the worker so the initial
	// running snapshot cannot leave an older durable notification pending.
	waitFor(conn, &seq, func(msg *sessionpb.LiveMessage) bool {
		for _, turn := range msg.GetSync().GetChangedTurns() {
			if turn.Id == current.ID && turn.Status == string(run.Queued) {
				return true
			}
		}
		return false
	})
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		run.NewWorker(
			repo.Conversations, repo.Projects, resolve, logger, controls, run.DefaultWorkerConcurrency,
			run.DefaultWorkspaceTimeouts(),
		).Serve(ctx)
	}()
	defer func() {
		cancel()
		<-workerDone
	}()
	waitFor(conn, &seq, func(msg *sessionpb.LiveMessage) bool {
		for _, turn := range msg.GetSync().GetChangedTurns() {
			if turn.Id == current.ID && len(turn.Parts) > 0 {
				return true
			}
		}
		for _, part := range msg.GetProgress().GetParts() {
			if part.GetReplace().GetText() == "initial text" {
				return true
			}
		}
		return false
	})
	agent.steps <- func(input run.Input) {
		input.ReportParts(0, []run.TurnPart{{Kind: "text", Text: "initial text and delta"}})
	}
	progress := waitFor(conn, &seq, func(msg *sessionpb.LiveMessage) bool { return len(msg.GetProgress().GetParts()) != 0 }).GetProgress()
	if progress.TurnId != current.ID || len(progress.Parts) != 1 || progress.Parts[0].GetAppend().GetText() != " and delta" {
		t.Fatalf("expected suffix-only progress: %v", progress)
	}
	agent.steps <- func(input run.Input) {
		input.ReportParts(1, []run.TurnPart{
			{Kind: "thinking", Text: "Earlier thought"},
			{Kind: "tool", Tool: "read", Status: string(run.Succeeded)},
			{Kind: "thinking", Text: "Current thought", Status: string(run.Running)},
		})
		input.FinalizeParts(3)
	}
	progress = waitFor(conn, &seq, func(msg *sessionpb.LiveMessage) bool { return msg.GetProgress().GetPartCount() == 4 }).GetProgress()
	if len(progress.Parts) != 3 || progress.Parts[0].Index != 1 || progress.Parts[0].GetReplace().GetText() != "Earlier thought" ||
		progress.Parts[1].Index != 2 || progress.Parts[1].GetReplace().GetStatus() != string(run.Succeeded) ||
		progress.Parts[2].GetReplace().GetText() != "Current thought" {
		t.Fatalf("expected the completed and current activity in the live delta: %v", progress)
	}
	_ = conn.Close()
	waitForBootstrapAndDeltaTiming(t, ctx, logs)

	resumed := dial(owner, "", nil)
	var resumedSeq uint32
	resume := waitFor(resumed, &resumedSeq, func(msg *sessionpb.LiveMessage) bool { return msg.GetSync() != nil }).GetSync()
	if len(resume.ChangedTurns) != 1 {
		t.Fatalf("reconnect did not reconcile current progress: %v", resume)
	}
	parts := resume.ChangedTurns[0].GetParts()
	if len(parts) != 4 || parts[0].Text != "initial text and delta" || parts[1].Text != "Earlier thought" ||
		parts[2].Tool != "read" || parts[2].Status != string(run.Succeeded) || parts[3].Text != "Current thought" {
		t.Fatalf("reconnect did not restore the whole live process: %v", parts)
	}
	agent.steps <- func(input run.Input) {
		input.ReportParts(3, []run.TurnPart{{Kind: "thinking", Text: "Current thought continues", Status: string(run.Running)}})
	}
	progress = waitFor(resumed, &resumedSeq, func(msg *sessionpb.LiveMessage) bool { return len(msg.GetProgress().GetParts()) > 0 }).GetProgress()
	if len(progress.Parts) != 1 || progress.Parts[0].Index != 3 || progress.Parts[0].GetAppend().GetText() != " continues" {
		t.Fatalf("expected an append after the finalized prefix: %v", progress)
	}
	revocable := dial(owner, "revocable", nil)
	var revocableSeq uint32
	waitFor(revocable, &revocableSeq, func(msg *sessionpb.LiveMessage) bool { return msg.GetSync() != nil })
	revoked.Store(true)
	if err := service.Steer(owner, entry.ID, current.ID, "Steer this turn."); err != nil {
		t.Fatal(err)
	}
	for {
		if _, _, err := revocable.ReadMessage(); err != nil {
			if !websocket.IsCloseError(err, 4401) {
				t.Fatalf("revoked subscription returned the wrong close code: %v", err)
			}
			break
		}
	}
	waitFor(resumed, &resumedSeq, func(msg *sessionpb.LiveMessage) bool {
		messages := msg.GetProgress().GetSteering().GetMessages()
		return len(messages) == 1 && !messages[0].Delivered
	})
	agent.steps <- func(input run.Input) { _ = input.Steering.Drain() }
	waitFor(resumed, &resumedSeq, func(msg *sessionpb.LiveMessage) bool {
		messages := msg.GetProgress().GetSteering().GetMessages()
		return len(messages) == 1 && messages[0].Delivered
	})
	for range run.TranscriptPageSize {
		queued, err := service.Submit(ctx, owner, entry.ID, "Later submission.", run.Payload{}, true)
		if err != nil {
			t.Fatal(err)
		}
		if err := service.Stop(ctx, owner, entry.ID, queued.ID); err != nil {
			t.Fatal(err)
		}
	}
	displaced := waitFor(resumed, &resumedSeq, func(msg *sessionpb.LiveMessage) bool {
		return msg.GetSync().GetEarlierTurnId() == current.ID
	}).GetSync()
	if len(displaced.TurnIds) != run.TranscriptPageSize || slices.Contains(displaced.TurnIds, current.ID) ||
		displaced.NextBeforeSequence != int32(current.Sequence+1) {
		t.Fatalf("displaced running turn changed the page or cursor: %v", displaced)
	}
	// Use a new watcher so remaining durable queue notifications cannot
	// coalesce this particular part change into another sync.
	_ = resumed.Close()
	resumed, resumedSeq = dial(owner, "", nil), 0
	reconnected := waitFor(resumed, &resumedSeq, func(msg *sessionpb.LiveMessage) bool { return msg.GetSync() != nil }).GetSync()
	if reconnected.GetEarlierTurnId() != current.ID {
		t.Fatalf("reconnect lost the displaced running turn: %v", reconnected)
	}
	agent.steps <- func(input run.Input) {
		input.ReportParts(3, []run.TurnPart{{Kind: "thinking", Text: "Current thought continues outside the page", Status: string(run.Running)}})
	}
	progress = waitFor(resumed, &resumedSeq, func(msg *sessionpb.LiveMessage) bool {
		return len(msg.GetProgress().GetParts()) > 0
	}).GetProgress()
	if progress.GetTurnId() != current.ID || len(progress.Parts) != 1 || progress.Parts[0].GetAppend().GetText() != " outside the page" {
		t.Fatalf("displaced turn no longer streams suffixes: %v", progress)
	}
	close(agent.done)
	final := waitFor(resumed, &resumedSeq, func(msg *sessionpb.LiveMessage) bool {
		return msg.GetSync().GetSession() != nil && !msg.GetSync().GetSession().Active
	}).GetSync()
	finished := slices.ContainsFunc(final.ChangedTurns, func(turn *sessionpb.Turn) bool {
		return turn.Id == current.ID && turn.Output == "Final reply."
	})
	if !finished || final.EarlierTurnId != current.ID ||
		len(final.TurnIds) != run.TranscriptPageSize || final.NextBeforeSequence != int32(current.Sequence+1) {
		t.Fatalf("unexpected terminal reconciliation: %v", final)
	}
}

func waitForBootstrapAndDeltaTiming(t *testing.T, ctx context.Context, logs timingLogs) {
	t.Helper()
	for {
		select {
		case entry := <-logs:
			if strings.Contains(entry, "phases.live_send_delta.ms=") {
				for _, phase := range []string{"live_bootstrap", "live_load_transcript", "live_build_delta", "protobuf_encode", "websocket_write"} {
					if !strings.Contains(entry, "phases."+phase+".ms=") {
						t.Errorf("live timing report is missing %s", phase)
					}
				}
				return
			}
		case <-ctx.Done():
			t.Fatal("missing live timing report after a bootstrap and delta")
		}
	}
}

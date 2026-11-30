package sqlstore_test

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/OXeu/shinona/internal/adapter/demo"
	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

func TestRemoteServiceObservesAndControlsWorker(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	workerDB := openComposerRepository(t, ctx)
	peerDB, err := sqlstore.Open(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = peerDB.Close() }()

	inputs := make(chan run.Input, 1)
	agent := remoteControlAgent{inputs: inputs}
	resolve := func(context.Context, string, string) (run.Target, error) {
		return run.Target{Name: "demo", Provider: demo.Provider{}, ResolveAgent: func(context.Context, string) (run.Agent, error) {
			return agent, nil
		}}, nil
	}
	controls := &run.Controls{}
	limits := run.DefaultWorkspaceTimeouts()
	stores := peerDB.RunStores()
	control := &countedRunControl{RunControlRepository: stores.RunControl}
	stores.RunControl = control
	service := run.NewService(stores, resolve, uuid.NewString, &run.Controls{}, nil, limits)
	session, err := service.CreateSession(ctx, "owner", "")
	if err != nil {
		t.Fatal(err)
	}
	queued, err := service.Submit(ctx, "owner", session.ID, "check progress", run.Payload{}, false)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		run.NewWorker(workerDB.Conversations, workerDB.Projects, resolve, slog.New(slog.DiscardHandler), controls, 1, limits).Serve(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()

	input := awaitInput(t, ctx, inputs, queued.Prompt)
	parts := []run.TurnPart{{Kind: "text", Text: "working"}}
	usage := run.ContextUsage{Tokens: 11, Window: 20}
	input.ReportParts(0, parts)
	input.ReportContext(usage)
	if err := service.Steer(ctx, "owner", session.ID, queued.ID, "remote steering"); err != nil {
		t.Fatal(err)
	}
	page := awaitTurn(t, ctx, service, session.ID, queued.ID, run.Running)
	item := page.Turns[0]
	if item.LiveContext != usage || !slices.Equal(item.Parts, parts) || page.RunningRevision != item.DatabaseRevision() ||
		len(item.Steering) != 1 || item.Steering[0].Text != "remote steering" || item.Steering[0].Delivered {
		t.Fatalf("remote page lost live state: %+v, %q", item, page.RunningRevision)
	}
	assertRemoteTranscriptSync(t, ctx, service, session.ID, item, input)
	if control.calls != 0 {
		t.Fatalf("page and sync made %d separate running-state queries", control.calls)
	}

	err = service.StreamTranscript(ctx, "owner", session.ID, func(stream run.TranscriptStream) error {
		batch, err := stream.Next()
		if err != nil {
			return err
		}
		if len(batch) != 1 || batch[0].LiveContext != usage || !slices.Equal(batch[0].Parts, parts) ||
			len(batch[0].Steering) != 1 || !batch[0].Steering[0].Delivered || stream.RunningRevision != batch[0].DatabaseRevision() {
			return fmt.Errorf("remote stream lost live state: %+v, %q", batch, stream.RunningRevision)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := service.Stop(ctx, "owner", session.ID, queued.ID); err != nil {
		t.Fatal(err)
	}
	stopped := awaitTurn(t, ctx, service, session.ID, queued.ID, run.Stopped)
	item = stopped.Turns[0]
	if len(item.Steering) != 1 || !item.Steering[0].Delivered {
		t.Fatalf("stopped worker lost steering: %+v", item)
	}
}

type countedRunControl struct {
	run.RunControlRepository
	calls int
}

func (r *countedRunControl) RunningTurnState(ctx context.Context, owner, id string) (string, string, error) {
	r.calls++
	return r.RunControlRepository.RunningTurnState(ctx, owner, id)
}

func assertRemoteTranscriptSync(t *testing.T, ctx context.Context, service *run.Service, session string, item run.Run, input run.Input) {
	t.Helper()
	query := run.TranscriptSyncQuery{
		Known:           map[string]run.TurnVersion{item.ID: {ID: item.ID, Status: item.Status, UpdatedAt: item.UpdatedAt}},
		RunningRevision: item.DatabaseRevision(),
	}
	update, err := service.TranscriptUpdate(ctx, "owner", session, query)
	if err != nil || update == nil || len(update.ChangedTurns) != 0 || update.RunningRevision != query.RunningRevision {
		t.Fatalf("unchanged live transcript: %+v, %v", update, err)
	}
	got := input.Steering.Drain()
	if !slices.Equal(got, []string{"remote steering"}) || len(input.Steering.Finish(ctx)) != 0 {
		t.Fatalf("worker did not consume steering exactly once: %v", got)
	}
	update, err = service.TranscriptUpdate(ctx, "owner", session, query)
	if err != nil || update == nil || len(update.ChangedTurns) != 1 || update.RunningRevision == query.RunningRevision {
		t.Fatalf("changed live transcript: %+v, %v", update, err)
	}
	changed := update.ChangedTurns[0]
	if !changed.UpdatedAt.Equal(item.UpdatedAt) || len(changed.Steering) != 1 || !changed.Steering[0].Delivered {
		t.Fatalf("delivery not reflected in incremental transcript: %+v", changed)
	}
}

type remoteControlAgent struct {
	inputs chan run.Input
}

func (a remoteControlAgent) Run(ctx context.Context, input run.Input, _ sandbox.Workspace) (run.Result, error) {
	a.inputs <- input
	<-ctx.Done()
	return run.Result{}, ctx.Err()
}

func awaitInput(t *testing.T, ctx context.Context, inputs <-chan run.Input, prompt string) run.Input {
	t.Helper()
	select {
	case input := <-inputs:
		if input.Prompt != prompt {
			t.Fatalf("started %q, expected %q", input.Prompt, prompt)
		}
		return input
	case <-ctx.Done():
		t.Fatalf("worker did not start %q", prompt)
		return run.Input{}
	}
}

func awaitTurn(t *testing.T, ctx context.Context, service *run.Service, session, id string, status run.Status) *run.Transcript {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		transcript, err := service.Transcript(ctx, "owner", session)
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(transcript.Turns, func(turn run.Run) bool { return turn.ID == id && turn.Status == status }) {
			return transcript
		}
		select {
		case <-ctx.Done():
			t.Fatalf("turn %s did not reach %s", id, status)
		case <-ticker.C:
		}
	}
}

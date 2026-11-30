package sqlstore

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
)

const runtimeOwner = "owner"

func openRuntimeStore(t *testing.T) *Database {
	t.Helper()
	db, err := Open(t.Context(), dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func runtimeSessions(t *testing.T, sessionIDs ...string) *Database {
	t.Helper()
	db := openRuntimeStore(t)
	seedAccounts(t, db, runtimeOwner)
	for _, id := range sessionIDs {
		newSession(t, db, runtimeOwner, id)
	}
	return db
}

func appendRuntimeTurn(t *testing.T, repo *ConversationStore, session, id string, at time.Time, payload run.Payload) run.Run {
	t.Helper()
	item, err := repo.Enqueue(t.Context(), run.Run{
		ID: id, SessionID: session, OwnerID: runtimeOwner, Status: run.Queued,
		Prompt: id, Payload: payload, CreatedAt: at, UpdatedAt: at,
	}, "Session", true)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func claimRuntimeTurn(t *testing.T, repo *ConversationStore, id, worker string, at time.Time, ttl time.Duration) run.Run {
	t.Helper()
	item, err := repo.ClaimStep(t.Context(), id, worker, at, ttl)
	if err != nil || item == nil || item.ID != id || item.Status != run.Running {
		t.Fatalf("claim %s: %+v, %v", id, item, err)
	}
	return *item
}

func assertRuntimeBlocked(t *testing.T, repo *ConversationStore, id string, at time.Time) {
	t.Helper()
	item, err := repo.ClaimStep(t.Context(), id, "other", at, time.Minute)
	if item != nil || err != nil {
		t.Fatalf("expected %q to be blocked: %+v, %v", id, item, err)
	}
}

func TestLiveProgressUsesRevisionAndKeepsDurableVersion(t *testing.T) {
	db := runtimeSessions(t, "session")
	repo, ctx := db.Conversations, t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	appendRuntimeTurn(t, repo, "session", "first", now, run.Payload{})
	claimed := claimRuntimeTurn(t, repo, "first", "worker", now, time.Minute)

	previous, err := repo.SessionListRevision(ctx, runtimeOwner)
	if err != nil {
		t.Fatal(err)
	}
	parts := []run.TurnPart{{Kind: "text", Text: "working"}}
	usage := run.ContextUsage{Tokens: 16, Window: 32, Estimated: true}
	if err := repo.SaveLiveProgress(ctx, claimed.ID, "other", parts, usage); !errors.Is(err, run.ErrNotRunning) {
		t.Fatalf("update accepted from another worker: %v", err)
	}
	if err := repo.SaveLiveProgress(ctx, claimed.ID, "worker", parts, usage); err != nil {
		t.Fatal(err)
	}
	renewed, err := repo.RenewLease(ctx, claimed.ID, "worker", now.Add(2*time.Minute))
	if err != nil || !renewed {
		t.Fatalf("renewed: %v, %v", renewed, err)
	}
	revision := claimed.LiveRevision + 1
	id, token, err := repo.RunningTurnState(ctx, runtimeOwner, "session")
	if err != nil || id != claimed.ID || token != (run.Run{ID: claimed.ID, LiveRevision: revision}).DatabaseRevision() {
		t.Fatalf("running revision: %q, %q, %v", id, token, err)
	}

	page, err := repo.TranscriptPage(ctx, runtimeOwner, "session", 0)
	if err != nil || page == nil || len(page.Turns) != 1 {
		t.Fatalf("live transcript: %+v, %v", page, err)
	}
	item := page.Turns[0]
	if !item.UpdatedAt.Equal(claimed.UpdatedAt) || item.LiveRevision != revision ||
		item.LiveContext != usage || !slices.Equal(item.Parts, parts) {
		t.Fatalf("live progress changed the durable version or was lost: %+v", item)
	}
	if current, err := repo.SessionListRevision(ctx, runtimeOwner); err != nil || current != previous {
		t.Fatalf("live progress changed the session list slot: %d to %d, %v", previous, current, err)
	}

	known := map[string]run.TurnVersion{id: {ID: id, Status: item.Status, UpdatedAt: item.UpdatedAt}}
	update, err := repo.TranscriptUpdate(ctx, runtimeOwner, "session", run.TranscriptUpdateQuery{
		Known: known, SkipRunningID: id, SkipRunningRevision: claimed.DatabaseRevision(),
	})
	if err != nil || update == nil || len(update.ChangedTurns) != 1 || update.ChangedTurns[0].LiveRevision != revision {
		t.Fatalf("stale running revision skipped a change: %+v, %v", update, err)
	}
}

func TestSweepExpiredLeasesStopsRequestedRunsAndPreservesCheckpoints(t *testing.T) {
	db := runtimeSessions(t, "stop", "resume", "current")
	repo, ctx := db.Conversations, t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	for _, id := range []string{"stop", "resume", "current"} {
		appendRuntimeTurn(t, repo, id, id, now, run.Payload{})
	}
	stopping := claimRuntimeTurn(t, repo, "stop", "old", now, time.Second)
	resuming := claimRuntimeTurn(t, repo, "resume", "old", now, 2*time.Second)
	claimRuntimeTurn(t, repo, "current", "current", now, time.Minute)
	checkpoint := run.StepCheckpoint{
		StepIndex: 4, AgentMessages: []byte("messages"), CompactedContext: []byte("context"),
		Parts: []run.TurnPart{{Kind: "thinking", Text: "working"}}, ContextTokens: 10, ContextWindow: 20,
		TokenUsage: &run.TokenUsage{Input: 16, Output: 4},
	}
	for _, item := range []run.Run{stopping, resuming} {
		if err := repo.SaveStepCheckpoint(ctx, item.ID, "old", checkpoint); err != nil {
			t.Fatal(err)
		}
	}
	message := run.SteeringMessage{ID: "requested", Text: "change"}
	if err := repo.EnqueueSteering(ctx, runtimeOwner, "stop", stopping.ID, message, now); err != nil {
		t.Fatal(err)
	}
	if err := repo.RequestStop(ctx, runtimeOwner, "stop", stopping.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := repo.YieldStep(ctx, stopping.ID, "old", 5); !errors.Is(err, run.ErrNotRunning) {
		t.Fatalf("a stopped run yielded its lease: %v", err)
	}
	sweepAt := now.Add(3 * time.Second)
	resumable, err := repo.SweepExpiredLeases(ctx, sweepAt, 1)
	if err != nil || len(resumable) != 0 {
		t.Fatalf("first sweep should stop the oldest expired lease: %+v, %v", resumable, err)
	}
	stopped, err := readStep(db.db.WithContext(ctx), stopping.ID)
	if err != nil || stopped.Status != run.Stopped || stopped.LeaseOwner != "" || stopped.LeaseExpiresAt != nil ||
		stopped.StopRequestedAt != nil || !stopped.UpdatedAt.Equal(sweepAt) || !slices.Equal(stopped.Steering, []run.SteeringMessage{message}) {
		t.Fatalf("stopped run: %+v, %v", stopped, err)
	}
	assertCheckpoint(t, stopped, checkpoint)
	resumable, err = repo.SweepExpiredLeases(ctx, sweepAt, 3)
	if err != nil || len(resumable) != 1 || resumable[0].ID != resuming.ID {
		t.Fatalf("second sweep should return the remaining expired lease: %+v, %v", resumable, err)
	}
	released := resumable[0]
	if released.Status != run.Running || released.LeaseOwner != "" || released.LeaseExpiresAt != nil ||
		released.StartedAt == nil || !released.StartedAt.Equal(now) || !released.UpdatedAt.Equal(now) {
		t.Fatalf("released run: %+v", released)
	}
	assertCheckpoint(t, released, checkpoint)
	assertRuntimeBlocked(t, repo, "current", sweepAt)

	resumed := claimRuntimeTurn(t, repo, released.ID, "new", sweepAt, time.Minute)
	assertCheckpoint(t, resumed, checkpoint)
	if !resumed.StartedAt.Equal(now) || !resumed.UpdatedAt.Equal(now) || resumed.LeaseOwner != "new" {
		t.Fatalf("resumed run lost its start timestamp: %+v", resumed)
	}
	completion := run.Completion{Status: run.Succeeded, UpdatedAt: sweepAt}
	if err := repo.CompleteStep(ctx, resumed.ID, "old", completion); !errors.Is(err, run.ErrNotRunning) {
		t.Fatalf("expired worker completed the run after takeover: %v", err)
	}
	if err := repo.CompleteStep(ctx, resumed.ID, "new", completion); err != nil {
		t.Fatal(err)
	}
	page, err := repo.TranscriptPage(ctx, runtimeOwner, "stop", 0)
	if err != nil || page == nil || page.Session.Active || !page.Session.UpdatedAt.Equal(sweepAt) {
		t.Fatalf("sweep did not update session activity: %+v, %v", page, err)
	}
}

func assertCheckpoint(t *testing.T, item run.Run, want run.StepCheckpoint) {
	t.Helper()
	if item.StepIndex != want.StepIndex || !slices.Equal(item.AgentMessages, want.AgentMessages) ||
		!slices.Equal(item.CompactedContext, want.CompactedContext) || !slices.Equal(item.Parts, want.Parts) ||
		item.ContextTokens != want.ContextTokens || item.ContextWindow != want.ContextWindow ||
		item.TokenUsage == nil || *item.TokenUsage != *want.TokenUsage {
		t.Fatalf("checkpoint changed: %+v, wanted %+v", item, want)
	}
}

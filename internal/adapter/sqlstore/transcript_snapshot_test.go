package sqlstore

import (
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/run"
)

func TestTranscriptReadsFreshSnapshotAfterPreflightChanges(t *testing.T) {
	const session = "snapshot"
	db := runtimeSessions(t, session)
	repo, ctx := db.Conversations, t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	first := appendRuntimeTurn(t, repo, session, "first", now, run.Payload{})
	claimRuntimeTurn(t, repo, first.ID, "worker", now, time.Minute)
	completedAt := now.Add(time.Second)
	if err := repo.CompleteStep(ctx, first.ID, "worker", run.Completion{Status: run.Succeeded, UpdatedAt: completedAt}); err != nil {
		t.Fatal(err)
	}
	idle, err := repo.TranscriptSyncState(ctx, runtimeOwner, session)
	if err != nil || idle == nil || idle.Session.Active {
		t.Fatalf("idle state: %+v, %v", idle, err)
	}
	secondAt := now.Add(2 * time.Second)
	second := appendRuntimeTurn(t, repo, session, "second", secondAt, run.Payload{})
	claimRuntimeTurn(t, repo, second.ID, "worker", secondAt, time.Minute)
	page, err := repo.TranscriptPage(run.WithTranscriptState(ctx, runtimeOwner, session, idle), runtimeOwner, session, 0)
	if err != nil || page == nil || page.HeadID != second.ID || !page.Session.Active || len(page.Turns) != 2 ||
		page.RunningRevision != page.Turns[1].DatabaseRevision() {
		t.Fatalf("page did not reload changed head and revision: %+v, %v", page, err)
	}
	parts := []run.TurnPart{{Kind: "text", Text: "new progress"}}
	if err := repo.SaveLiveProgress(ctx, second.ID, "worker", parts, run.ContextUsage{}); err != nil {
		t.Fatal(err)
	}
	message := run.SteeringMessage{ID: "steer", Text: "continue"}
	if err := repo.EnqueueSteering(ctx, runtimeOwner, session, second.ID, message, secondAt); err != nil {
		t.Fatal(err)
	}
	known := map[string]run.TurnVersion{
		first.ID:  {ID: first.ID, UpdatedAt: completedAt, Status: run.Succeeded},
		second.ID: {ID: second.ID, UpdatedAt: secondAt, Status: run.Running},
	}
	stale := run.WithTranscriptState(ctx, runtimeOwner, session, &page.TranscriptState)
	update, err := repo.TranscriptUpdate(stale, runtimeOwner, session, run.TranscriptUpdateQuery{
		Known: known, SkipRunningRevision: page.RunningRevision,
	})
	if err != nil || update == nil || len(update.ChangedTurns) != 1 || update.RunningRevision == page.RunningRevision {
		t.Fatalf("update did not reload changed running revision: %+v, %v", update, err)
	}
	turn := update.ChangedTurns[0]
	if turn.ID != second.ID || turn.DatabaseRevision() != update.RunningRevision || len(turn.Parts) != 1 ||
		turn.Parts[0] != parts[0] || len(turn.Steering) != 1 || turn.Steering[0] != message {
		t.Fatalf("update mixed snapshots: %+v", turn)
	}
}

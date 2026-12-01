package sqlstore

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/timing"
)

func TestClaimStepTruncatesMySQLStartTime(t *testing.T) {
	if dbtest.Engine() != dbtest.EngineMySQL {
		t.Skip("requires MySQL timestamp precision")
	}
	db := runtimeSessions(t, "session")
	now := time.Date(2026, 12, 1, 0, 0, 0, 123456789, time.UTC)
	appendRuntimeTurn(t, db.Conversations, "session", "turn", now, run.Payload{})
	claimed := claimRuntimeTurn(t, db.Conversations, "turn", "worker", now, time.Minute)
	want := now.Truncate(time.Microsecond)
	if claimed.StartedAt == nil || !claimed.StartedAt.Equal(want) || !claimed.UpdatedAt.Equal(want) {
		t.Fatalf("started_at = %v, updated_at = %v, want both %v", claimed.StartedAt, claimed.UpdatedAt, want)
	}
}

func TestClaimStepCoordinatesInstancesAndPreservesSessionOrder(t *testing.T) {
	db := runtimeSessions(t, "one", "two")
	other := openRuntimeStore(t)
	repo, ctx := db.Conversations, t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	appendRuntimeTurn(t, repo, "one", "first", now, run.Payload{})
	appendRuntimeTurn(t, repo, "one", "second", now, run.Payload{})
	appendRuntimeTurn(t, repo, "two", "parallel", now, run.Payload{})
	assertRuntimeBlocked(t, repo, "second", now)

	locked, err := db.Projects.AcquireProjectLock(ctx, runtimeOwner, "", "changer", now, time.Minute)
	if err != nil || !locked {
		t.Fatalf("acquire default project lock: %v, %v", locked, err)
	}
	for _, id := range []string{"first", "second", "parallel"} {
		assertRuntimeBlocked(t, other.Conversations, id, now)
	}
	if err := other.Projects.ReleaseProjectLock(ctx, runtimeOwner, "", "other"); err != nil {
		t.Fatal(err)
	}
	assertRuntimeBlocked(t, other.Conversations, "first", now)
	if err := db.Projects.ReleaseProjectLock(ctx, runtimeOwner, "", "changer"); err != nil {
		t.Fatal(err)
	}

	assertSingleClaim(t, repo, other.Conversations, now)
	assertRuntimeBlocked(t, other.Conversations, "second", now)
	claimRuntimeTurn(t, other.Conversations, "parallel", "parallel-worker", now, time.Minute)
	locked, err = other.Projects.AcquireProjectLock(ctx, runtimeOwner, "", "changer", now, time.Minute)
	if err != nil || locked {
		t.Fatalf("workspace lock acquired over running turns: %v, %v", locked, err)
	}

	later := now.Add(2 * time.Minute)
	if eligible, err := repo.NextEligibleRun(ctx, runtimeOwner, "one"); eligible != nil || err != nil {
		t.Fatalf("currently leased session was eligible: %+v, %v", eligible, err)
	}
	resumed := claimRuntimeTurn(t, other.Conversations, "first", "takeover", later, time.Minute)
	if resumed.StartedAt == nil || !resumed.StartedAt.Equal(now) || !resumed.UpdatedAt.Equal(now) || resumed.LiveRevision != 2 {
		t.Fatalf("expired takeover changed the original run: %+v", resumed)
	}
	if err := repo.YieldStep(ctx, resumed.ID, "takeover", 8); err != nil {
		t.Fatal(err)
	}
	next, err := repo.NextEligibleRun(ctx, runtimeOwner, "one")
	if err != nil || next == nil || next.ID != resumed.ID || next.StepIndex != 8 {
		t.Fatalf("yielded run not eligible for the next step: %+v, %v", next, err)
	}
	again := claimRuntimeTurn(t, repo, resumed.ID, "next-step", later, time.Minute)
	if again.StepIndex != 8 || !again.StartedAt.Equal(now) {
		t.Fatalf("resume after yield: %+v", again)
	}
}

func assertSingleClaim(t *testing.T, first, other *ConversationStore, now time.Time) {
	t.Helper()
	start := make(chan struct{})
	claims := make(chan *run.Run, 2)
	var workers sync.WaitGroup
	for owner, repo := range map[string]*ConversationStore{"first": first, "other": other} {
		workers.Go(func() {
			<-start
			claimed, err := repo.ClaimStep(t.Context(), "first", owner, now, time.Minute)
			if err != nil {
				t.Errorf("concurrent claim: %v", err)
			}
			claims <- claimed
		})
	}
	close(start)
	workers.Wait()
	close(claims)
	count := 0
	for item := range claims {
		if item != nil {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected one claim, got %d", count)
	}
}

func TestRequestStopHandlesQueuedUnleasedAndLeasedRuns(t *testing.T) {
	db := runtimeSessions(t, "queued", "unleased", "leased")
	repo, ctx := db.Conversations, t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	for _, id := range []string{"queued", "unleased", "leased"} {
		appendRuntimeTurn(t, repo, id, id, now, run.Payload{})
	}
	unleased := claimRuntimeTurn(t, repo, "unleased", "worker", now, time.Minute)
	if err := repo.YieldStep(ctx, unleased.ID, unleased.LeaseOwner, 1); err != nil {
		t.Fatal(err)
	}
	leased := claimRuntimeTurn(t, repo, "leased", "worker", now, time.Minute)
	stopAt := now.Add(time.Second)
	if err := repo.RequestStop(ctx, "foreign", "leased", leased.ID, stopAt); !errors.Is(err, run.ErrNotRunning) {
		t.Fatalf("cross-account stop: %v", err)
	}
	for _, id := range []string{"queued", "unleased"} {
		if err := repo.RequestStop(ctx, runtimeOwner, id, id, stopAt); err != nil {
			t.Fatal(err)
		}
		step, err := readStep(db.db.WithContext(ctx), id)
		if err != nil || step.Status != run.Stopped || !step.UpdatedAt.Equal(stopAt) || step.StopRequestedAt != nil {
			t.Fatalf("stop %s: %+v, %v", id, step, err)
		}
		if id == unleased.ID && (step.StartedAt == nil || !step.StartedAt.Equal(now)) {
			t.Fatalf("stop discarded the original start: %+v", step)
		}
	}
	if err := repo.StopAccountRuns(ctx, runtimeOwner, stopAt); err != nil {
		t.Fatal(err)
	}
	if err := repo.RequestStop(ctx, runtimeOwner, "leased", leased.ID, stopAt.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	requested, err := repo.StopRequested(ctx, leased.ID)
	if err != nil || !requested {
		t.Fatalf("missing stop request: %v, %v", requested, err)
	}
	step, err := readStep(db.db.WithContext(ctx), leased.ID)
	if err != nil || step.Status != run.Running || step.LeaseOwner != leased.LeaseOwner || !step.UpdatedAt.Equal(now) ||
		step.StopRequestedAt == nil || !step.StopRequestedAt.Equal(stopAt) || step.LiveRevision != leased.LiveRevision+1 {
		t.Fatalf("stop overwrote a leased turn or changed its durable version: %+v, %v", step, err)
	}
	assertRuntimeBlocked(t, repo, leased.ID, now.Add(time.Hour))
	if err := repo.CompleteStep(ctx, leased.ID, leased.LeaseOwner, run.Completion{Status: run.Succeeded, UpdatedAt: stopAt}); err != nil {
		t.Fatal(err)
	}
	step, err = readStep(db.db.WithContext(ctx), leased.ID)
	if err != nil || step.Status != run.Stopped || step.LeaseOwner != "" || step.LeaseExpiresAt != nil || step.StopRequestedAt != nil {
		t.Fatalf("completion lost the stop request or retained the lease: %+v, %v", step, err)
	}
}

func TestProjectChangeAndRunClaimAreMutuallyExclusive(t *testing.T) {
	db := runtimeSessions(t, "session")
	peer, ctx := openRuntimeStore(t), t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	appendRuntimeTurn(t, db.Conversations, "session", "turn", now, run.Payload{})
	start := make(chan struct{})
	var workers sync.WaitGroup
	var locked bool
	var claimed *run.Run
	workers.Go(func() {
		<-start
		var err error
		locked, err = peer.Projects.AcquireProjectLock(ctx, runtimeOwner, "", "change", now, time.Second)
		if err != nil {
			t.Errorf("acquire project lock: %v", err)
		}
	})
	workers.Go(func() {
		<-start
		var err error
		claimed, err = db.Conversations.ClaimStep(ctx, "turn", "worker", now, time.Minute)
		if err != nil {
			t.Errorf("claim step: %v", err)
		}
	})
	close(start)
	workers.Wait()
	if locked == (claimed != nil) {
		t.Fatalf("exactly one operation must succeed: lock=%v, claimed=%+v", locked, claimed)
	}
	if locked {
		claimedRun := claimRuntimeTurn(t, db.Conversations, "turn", "worker", now.Add(time.Second), time.Minute)
		claimed = &claimedRun
	}
	if err := db.Conversations.CompleteStep(ctx, claimed.ID, "worker", run.Completion{
		Status: run.Succeeded, UpdatedAt: now.Add(2 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	locked, err := peer.Projects.AcquireProjectLock(ctx, runtimeOwner, "", "next-change", now.Add(2*time.Second), time.Minute)
	if err != nil || !locked {
		t.Fatalf("expired lock could not be replaced: %v, %v", locked, err)
	}
	if err := db.Projects.ReleaseProjectLock(ctx, runtimeOwner, "", "change"); err != nil {
		t.Fatal(err)
	}
	locked, err = db.Projects.AcquireProjectLock(ctx, runtimeOwner, "", "third-change", now.Add(3*time.Second), time.Minute)
	if err != nil || locked {
		t.Fatalf("former holder released the replacement lock: %v, %v", locked, err)
	}
}

func TestIdleClaimStepRecordsOneQuery(t *testing.T) {
	db := runtimeSessions(t, "idle")
	ctx, recorder := timing.WithRecorder(t.Context())
	item, err := db.Conversations.ClaimStep(ctx, "", "worker", time.Now().UTC(), time.Minute)
	if item != nil || err != nil {
		t.Fatalf("idle claim = %+v, %v", item, err)
	}
	assertOneTranscriptDBCall(t, db, recorder)
}

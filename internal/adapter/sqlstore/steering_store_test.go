package sqlstore

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/run"
)

func TestSteeringStoreMovesDrainsAndSnapshotsMessages(t *testing.T) {
	db := runtimeSessions(t, "session")
	worker, peer, ctx := db.Conversations, openRuntimeStore(t).Conversations, t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	appendRuntimeTurn(t, worker, "session", "active", now, run.Payload{})
	active := claimRuntimeTurn(t, worker, "active", "worker", now, time.Minute)
	appendRuntimeTurn(t, worker, "session", "from-queue", now, run.Payload{})
	appendRuntimeTurn(t, worker, "session", "with-images", now, run.Payload{
		Images: []run.Image{{Name: "photo.png", MediaType: "image/png", Data: "iVBORw0KGgo="}},
	})

	if err := peer.SteerQueued(ctx, runtimeOwner, "session", "with-images", active.ID, now); !errors.Is(err, run.ErrImages) {
		t.Fatalf("image-bearing turn was steered: %v", err)
	}
	first := run.SteeringMessage{ID: "first", Text: "supplement"}
	if err := peer.EnqueueSteering(ctx, "unknown", "session", active.ID, first, now); !errors.Is(err, run.ErrNotRunning) {
		t.Fatalf("cross-account enqueue: %v", err)
	}
	if err := peer.EnqueueSteering(ctx, runtimeOwner, "session", active.ID, first, now); err != nil {
		t.Fatal(err)
	}
	draft, err := peer.TakeSteering(ctx, runtimeOwner, "session", active.ID, first.ID)
	if err != nil || draft.Prompt != first.Text || len(draft.Images) != 0 {
		t.Fatalf("take steering: %+v, %v", draft, err)
	}
	if _, err := peer.TakeSteering(ctx, runtimeOwner, "session", active.ID, first.ID); !errors.Is(err, run.ErrNotRunning) {
		t.Fatalf("steering was taken twice: %v", err)
	}

	if err := peer.SteerQueued(ctx, runtimeOwner, "session", "from-queue", active.ID, now); err != nil {
		t.Fatal(err)
	}
	toQueue := run.SteeringMessage{ID: "requeue", Text: "do later"}
	if err := peer.EnqueueSteering(ctx, runtimeOwner, "session", active.ID, toQueue, now); err != nil {
		t.Fatal(err)
	}
	if err := peer.QueueSteering(ctx, run.Run{
		ID: "new-queue", OwnerID: runtimeOwner, SessionID: "session", CreatedAt: now, UpdatedAt: now,
	}, active.ID, toQueue.ID); err != nil {
		t.Fatal(err)
	}

	last := run.SteeringMessage{ID: "last", Text: "second delivery"}
	if err := peer.EnqueueSteering(ctx, runtimeOwner, "session", active.ID, last, now); err != nil {
		t.Fatal(err)
	}
	if _, err := worker.DrainLeasedSteering(ctx, active.ID, "wrong-worker"); !errors.Is(err, run.ErrNotRunning) {
		t.Fatalf("another worker drained the mailbox: %v", err)
	}
	got, err := worker.DrainLeasedSteering(ctx, active.ID, "worker")
	if err != nil || !slices.Equal(got, []string{"from-queue", last.Text}) {
		t.Fatalf("drain got %v, %v", got, err)
	}
	if got, err := worker.DrainLeasedSteering(ctx, active.ID, active.LeaseOwner); err != nil || len(got) != 0 {
		t.Fatalf("double delivery: %v, %v", got, err)
	}
	last.Delivered = true
	waiting := run.SteeringMessage{ID: "waiting", Text: "not delivered"}
	if err := peer.EnqueueSteering(ctx, runtimeOwner, "session", active.ID, waiting, now); err != nil {
		t.Fatal(err)
	}
	want := []run.SteeringMessage{{ID: "from-queue", Text: "from-queue", Delivered: true}, last, waiting}
	messages, err := listSteering(peer.read.WithContext(ctx), active.ID)
	if err != nil || !slices.Equal(messages, want) {
		t.Fatalf("steering timeline: %+v, %v", messages, err)
	}
	page, err := peer.TranscriptPage(ctx, runtimeOwner, "session", 0)
	if err != nil || page == nil || len(page.Turns) != 3 {
		t.Fatalf("transcript after moves: %+v, %v", page, err)
	}
	item := page.Turns[0]
	if !slices.Equal(item.Steering, want) || !item.UpdatedAt.Equal(active.UpdatedAt) || item.LiveRevision != active.LiveRevision+8 {
		t.Fatalf("live turn changed its durable version or lost steering: %+v", item)
	}
	if queued := page.Turns[2]; queued.ID != "new-queue" || queued.Prompt != toQueue.Text || queued.Status != run.Queued {
		t.Fatalf("queued from steering: %+v", queued)
	}
	if err := worker.CompleteStep(ctx, item.ID, "worker", run.Completion{Status: run.Failed, UpdatedAt: now.Add(time.Second)}); err != nil {
		t.Fatal(err)
	}
	completed, err := readStep(db.db.WithContext(ctx), item.ID)
	if err != nil || completed.Status != run.Failed || !slices.Equal(completed.Steering, want) {
		t.Fatalf("completion steering snapshot: %+v, %v", completed, err)
	}
}

func TestSteeringAndTurnQueueAdmissionsAreAtomic(t *testing.T) {
	db := runtimeSessions(t, "session")
	repo, ctx := db.Conversations, t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	appendRuntimeTurn(t, repo, "session", "active", now, run.Payload{})
	active := claimRuntimeTurn(t, repo, "active", "worker", now, time.Minute)
	for i := range 7 {
		appendRuntimeTurn(t, repo, "session", fmt.Sprintf("queued-%d", i), now, run.Payload{})
	}
	for i := range 16 {
		message := run.SteeringMessage{ID: fmt.Sprintf("steer-%d", i), Text: "instruction"}
		if err := repo.EnqueueSteering(ctx, runtimeOwner, "session", active.ID, message, now); err != nil {
			t.Fatalf("enqueue steering %d: %v", i, err)
		}
	}
	extra := run.SteeringMessage{ID: "overflow", Text: "one too many"}
	if err := repo.EnqueueSteering(ctx, runtimeOwner, "session", active.ID, extra, now); !errors.Is(err, run.ErrQueueFull) {
		t.Fatalf("steering admission: %v", err)
	}
	if err := repo.SteerQueued(ctx, runtimeOwner, "session", "queued-0", active.ID, now); !errors.Is(err, run.ErrQueueFull) {
		t.Fatalf("move into full steering queue: %v", err)
	}
	item := run.Run{ID: "new", SessionID: "session", OwnerID: runtimeOwner, CreatedAt: now, UpdatedAt: now}
	if err := repo.QueueSteering(ctx, item, active.ID, "steer-0"); !errors.Is(err, run.ErrQueueFull) {
		t.Fatalf("move into full turn queue: %v", err)
	}
	if _, err := repo.TakeQueued(ctx, runtimeOwner, "session", "queued-0", now); err != nil {
		t.Fatalf("failed steering move lost its queued turn: %v", err)
	}
	if err := repo.QueueSteering(ctx, item, active.ID, "steer-0"); err != nil {
		t.Fatalf("failed queuing move lost its steering message: %v", err)
	}
	if err := repo.EnqueueSteering(ctx, runtimeOwner, "session", active.ID, extra, now); err != nil {
		t.Fatalf("move did not free a steering slot: %v", err)
	}
	if got, err := repo.DrainLeasedSteering(ctx, active.ID, active.LeaseOwner); err != nil || len(got) != 16 {
		t.Fatalf("drain should deliver the bounded batch: %v, %v", got, err)
	}
	afterDrain := run.SteeringMessage{ID: "after-drain", Text: "later"}
	if err := repo.EnqueueSteering(ctx, runtimeOwner, "session", active.ID, afterDrain, now); err != nil {
		t.Fatalf("delivered history counts against pending steering: %v", err)
	}
}

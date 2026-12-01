package sqlstore

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/run"
)

func TestClaimResumesCheckpointPartsAfterInterruptedLiveProgress(t *testing.T) {
	db := runtimeSessions(t, "session")
	repo, ctx, now := db.Conversations, t.Context(), time.Now().UTC()
	item := appendRuntimeTurn(t, repo, "session", "first", now, run.Payload{})
	claimRuntimeTurn(t, repo, item.ID, "first-worker", now, time.Second)
	checkpoint := run.StepCheckpoint{
		StepIndex: 2, Parts: []run.TurnPart{{Kind: "ui", Text: "completed view"}},
		AgentMessages: []byte("checkpoint messages"), CompactedContext: []byte("checkpoint context"),
		ContextTokens: 42, ContextWindow: 50, TokenUsage: &run.TokenUsage{Input: 42},
	}
	if err := repo.SaveStepCheckpoint(ctx, item.ID, "first-worker", checkpoint); err != nil {
		t.Fatal(err)
	}
	partial := append(slices.Clone(checkpoint.Parts), run.TurnPart{Kind: "text", Text: "streamed before interruption"})
	if err := repo.SaveLiveProgress(ctx, item.ID, "first-worker", partial, run.ContextUsage{}); err != nil {
		t.Fatal(err)
	}
	reclaimed := claimRuntimeTurn(t, repo, item.ID, "second-worker", now.Add(2*time.Second), time.Minute)
	if reclaimed.Checkpoint == nil || !slices.Equal(reclaimed.Parts, checkpoint.Parts) ||
		!slices.Equal(reclaimed.Checkpoint.Parts, checkpoint.Parts) ||
		!slices.Equal(reclaimed.Checkpoint.AgentMessages, checkpoint.AgentMessages) ||
		!slices.Equal(reclaimed.Checkpoint.CompactedContext, checkpoint.CompactedContext) ||
		reclaimed.Checkpoint.StepIndex != checkpoint.StepIndex || reclaimed.Checkpoint.ContextTokens != checkpoint.ContextTokens ||
		reclaimed.Checkpoint.ContextWindow != checkpoint.ContextWindow || reclaimed.Checkpoint.TokenUsage == nil ||
		*reclaimed.Checkpoint.TokenUsage != *checkpoint.TokenUsage {
		t.Fatalf("checkpoint did not survive live updates: %+v", reclaimed.Checkpoint)
	}
}

func TestStepSteeringDeliveryAndCheckpointCommitTogether(t *testing.T) {
	db := runtimeSessions(t, "session")
	repo, ctx, now := db.Conversations, t.Context(), time.Now().UTC()
	item := appendRuntimeTurn(t, repo, "session", "first", now, run.Payload{})
	claimRuntimeTurn(t, repo, item.ID, "worker", now, time.Minute)
	message := run.SteeringMessage{ID: "new", Text: "please continue"}
	if err := repo.EnqueueSteering(ctx, item.OwnerID, item.SessionID, item.ID, message, now); err != nil {
		t.Fatal(err)
	}
	completion := run.Completion{Status: run.Succeeded, UpdatedAt: now}
	if err := repo.CompleteStep(ctx, item.ID, "worker", completion); !errors.Is(err, run.ErrPendingSteering) {
		t.Fatalf("completion raced with steering: %v", err)
	}
	failedSave := errors.New("checkpoint construction failed")
	if err := repo.CheckpointSteering(ctx, item.ID, "worker", func([]string) (run.StepCheckpoint, error) {
		return run.StepCheckpoint{}, failedSave
	}); !errors.Is(err, failedSave) {
		t.Fatalf("unexpected checkpoint failure: %v", err)
	}
	if messages, err := listSteering(db.read.WithContext(ctx), item.ID); err != nil || !slices.Equal(messages, []run.SteeringMessage{message}) {
		t.Fatalf("steering was consumed by rolled-back delivery: %+v, %v", messages, err)
	}
	if err := repo.CheckpointSteering(ctx, item.ID, "worker", func(texts []string) (run.StepCheckpoint, error) {
		if !slices.Equal(texts, []string{message.Text}) {
			t.Errorf("checkpoint got steering %v", texts)
		}
		return run.StepCheckpoint{AgentMessages: []byte(message.Text)}, nil
	}); err != nil {
		t.Fatal(err)
	}
	message.Delivered = true
	if messages, err := listSteering(db.read.WithContext(ctx), item.ID); err != nil || !slices.Equal(messages, []run.SteeringMessage{message}) {
		t.Fatalf("committed steering = %+v, %v", messages, err)
	}
	claimed, err := readStep(db.db.WithContext(ctx), item.ID)
	if err != nil || claimed.Checkpoint == nil || string(claimed.Checkpoint.AgentMessages) != message.Text {
		t.Fatalf("committed checkpoint = %+v, %v", claimed.Checkpoint, err)
	}
}

func TestListEligibleRunsFindsOrphanedAndYieldedSessionHeads(t *testing.T) {
	db := runtimeSessions(t, "orphaned", "resumable", "busy")
	repo, now := db.Conversations, time.Now().UTC()
	for _, id := range []string{"orphaned", "resumable", "busy"} {
		appendRuntimeTurn(t, repo, id, id, now, run.Payload{})
		appendRuntimeTurn(t, repo, id, id+"-next", now.Add(time.Second), run.Payload{})
	}
	claimRuntimeTurn(t, repo, "resumable", "worker", now, time.Minute)
	claimRuntimeTurn(t, repo, "busy", "worker", now, time.Minute)
	if err := repo.YieldStep(t.Context(), "resumable", "worker", 1); err != nil {
		t.Fatal(err)
	}
	items, err := repo.ListEligibleRuns(t.Context(), now, 10)
	if err != nil || len(items) != 2 || items[0].ID != "orphaned" || items[1].ID != "resumable" {
		t.Fatalf("eligible run heads = %+v, error %v", items, err)
	}
}

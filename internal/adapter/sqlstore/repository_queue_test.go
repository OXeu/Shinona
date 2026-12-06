package sqlstore

import (
	"context"
	"slices"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
)

func TestRetryCopiesStoredAttachmentsInSQLite(t *testing.T) {
	dbtest.SkipUnlessSQLite(t, "the fixture writes an inline image with the SQLite json_set function")
	ctx := t.Context()
	repo, err := Open(ctx, dbtest.DSNNamed(t, "retry"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	seedAccounts(t, repo, "owner")
	newSession(t, repo, "owner", "session")
	now := time.Now().UTC()
	images := []run.Image{
		{Name: "stored.png", MediaType: "image/png", Data: "c3RvcmVk"},
		{Name: "legacy.png", MediaType: "image/png", Data: "bGVnYWN5"},
	}
	original := run.Run{
		ID: "original", OwnerID: "owner", SessionID: "session", Prompt: "retry me", Status: run.Failed,
		CreatedAt: now, UpdatedAt: now, Payload: run.Payload{Images: images},
	}
	if _, err := repo.Conversations.Enqueue(ctx, original, "", false); err != nil {
		t.Fatal(err)
	}
	if err := repo.db.Delete(&runAttachmentRow{}, "turn_id = ? AND position = 1", original.ID).Error; err != nil {
		t.Fatal(err)
	}
	err = repo.db.Callback().Create().Before("gorm:create").Register("test:retry-inline-images-only", func(db *gorm.DB) {
		if db.Statement.Table != "run_attachments" {
			return
		}
		images, ok := db.Statement.Dest.(*[]runAttachmentRow)
		if !ok || len(*images) != 1 || (*images)[0].Position != 1 {
			t.Error("only the inline image should be inserted through Go")
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	retry := run.Run{ID: "retry", OwnerID: "owner", SessionID: "session", RetryOf: original.ID, Status: run.Queued, CreatedAt: now, UpdatedAt: now}
	if _, err := repo.Conversations.EnqueueRetry(ctx, retry, run.RetryOptions{}); err == nil {
		t.Fatal("retry accepted a missing original image")
	}
	state, err := repo.Conversations.TranscriptState(ctx, retry.OwnerID, retry.SessionID)
	if err != nil || state == nil || state.HeadID != original.ID || state.Session.TurnCount != 1 || state.Session.Active {
		t.Fatalf("failed retry changed the session: %+v, %v", state, err)
	}
	// Exercise an older inline image alongside one already in the BLOB table.
	if err := repo.db.Exec(`UPDATE runs SET payload = json_set(payload, '$.images[1].data', ?) WHERE id = ?`, images[1].Data, original.ID).Error; err != nil {
		t.Fatal(err)
	}
	queued, err := repo.Conversations.EnqueueRetry(ctx, retry, run.RetryOptions{Model: "another-model"})
	if err != nil || queued.ID != original.ID || queued.Sequence != 1 || queued.Prompt != original.Prompt ||
		queued.Payload.Options.Model != "another-model" || !slices.Equal(queued.Payload.Images, images) {
		t.Fatalf("retry changed the turn identity, prompt, options or images: %+v, %v", queued, err)
	}
	for index, want := range []string{"stored", "legacy"} {
		attachment, err := repo.Conversations.Attachment(ctx, retry.OwnerID, retry.SessionID, queued.ID, index)
		if err != nil || attachment == nil || string(attachment.Data) != want {
			t.Fatalf("retry image %d was not persisted: %+v, %v", index, attachment, err)
		}
	}
}

func TestRetryResumesFailedTurnFromSavedHistory(t *testing.T) {
	ctx := t.Context()
	repo, err := Open(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	seedAccounts(t, repo, "owner")
	newSession(t, repo, "owner", "session")

	now := time.Now().UTC()
	turn := run.Run{ID: "turn-1", OwnerID: "owner", SessionID: "session", Prompt: "inspect files", Status: run.Queued, CreatedAt: now, UpdatedAt: now}
	if _, err := repo.Conversations.Enqueue(ctx, turn, turn.Prompt, false); err != nil {
		t.Fatal(err)
	}
	claimed := claimRuntimeTurn(t, repo.Conversations, turn.ID, "worker-1", now, time.Hour)
	savedParts := []run.TurnPart{{Kind: "tool", Tool: "read", Status: "done"}}
	checkpoint := run.StepCheckpoint{
		StepIndex:     1,
		Parts:         savedParts,
		AgentMessages: []byte(`[{"role":"assistant","content":[]}]`),
		ContextTokens: 321,
		ContextWindow: 4096,
	}
	if err := repo.Conversations.SaveStepCheckpoint(ctx, claimed.ID, "worker-1", checkpoint); err != nil {
		t.Fatal(err)
	}
	failedParts := append(slices.Clone(savedParts), run.TurnPart{Kind: "failure", Text: "model", Output: "502 bad gateway"})
	failedResult := run.Result{
		Parts: failedParts, AgentMessages: checkpoint.AgentMessages,
		ContextTokens: checkpoint.ContextTokens, ContextWindow: checkpoint.ContextWindow,
	}
	if err := repo.Conversations.CompleteStep(ctx, claimed.ID, "worker-1", run.Completion{
		Status: run.Failed, UpdatedAt: now.Add(time.Second), Result: failedResult,
	}); err != nil {
		t.Fatal(err)
	}

	retried, err := repo.Conversations.EnqueueRetry(ctx, run.Run{
		ID: "ignored-new-id", OwnerID: "owner", SessionID: "session", RetryOf: turn.ID,
		Status: run.Queued, CreatedAt: now.Add(2 * time.Second), UpdatedAt: now.Add(2 * time.Second),
	}, run.RetryOptions{Model: "next-model"})
	if err != nil {
		t.Fatal(err)
	}
	if retried.ID != turn.ID || retried.Sequence != 1 || retried.Status != run.Queued ||
		!slices.Equal(retried.Parts, savedParts) || retried.Payload.Options.Model != "next-model" {
		t.Fatalf("retried turn = %+v, want original turn restored to saved parts", retried)
	}
	resumed := claimRuntimeTurn(t, repo.Conversations, turn.ID, "worker-2", now.Add(3*time.Second), time.Hour)
	if resumed.Checkpoint == nil || resumed.Checkpoint.StepIndex != 1 ||
		string(resumed.Checkpoint.AgentMessages) != string(checkpoint.AgentMessages) ||
		!slices.Equal(resumed.Checkpoint.Parts, savedParts) {
		t.Fatalf("resumed retry lost saved checkpoint history: %+v", resumed.Checkpoint)
	}
	state, err := repo.Conversations.TranscriptState(ctx, "owner", "session")
	if err != nil || state == nil || state.Session.TurnCount != 1 || state.HeadID != turn.ID {
		t.Fatalf("retry created an extra turn: %+v, %v", state, err)
	}
}

func TestClaimStepSkipsWriterWhenNothingCanRun(t *testing.T) {
	dbtest.SkipUnlessSQLite(t, "the read pool probe is SQLite specific")
	ctx := t.Context()
	repo, err := Open(ctx, dbtest.DSNNamed(t, "queue"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	assertIdle := func(t *testing.T) {
		t.Helper()
		tx := repo.db.WithContext(t.Context()).Begin()
		if tx.Error != nil {
			t.Fatal(tx.Error)
		}
		defer tx.Rollback()
		probe, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		if item, err := repo.Conversations.ClaimStep(probe, "", "test-worker", time.Now().UTC(), time.Hour); err != nil || item != nil {
			t.Fatalf("empty claim waited for the writer: %+v, %v", item, err)
		}
	}
	t.Run("empty", assertIdle)
	seedAccounts(t, repo, "owner")
	newSession(t, repo, "owner", "running-session")
	newSession(t, repo, "owner", "waiting-session")
	now := time.Now().UTC()
	for _, item := range []run.Run{
		{ID: "running", OwnerID: "owner", SessionID: "running-session", Status: run.Queued, CreatedAt: now, UpdatedAt: now},
		{ID: "waiting", OwnerID: "owner", SessionID: "waiting-session", Status: run.Queued, CreatedAt: now, UpdatedAt: now},
	} {
		if _, err := repo.Conversations.Enqueue(ctx, item, "", false); err != nil {
			t.Fatal(err)
		}
	}
	claimRuntimeTurn(t, repo.Conversations, "running", "test-worker", now, time.Hour)
	// A turn of another session does not wait for the running session, even
	// when both sessions use the default project.
	if claim, err := repo.Conversations.ClaimStep(ctx, "", "test-worker", now, time.Hour); err != nil || claim == nil || claim.ID != "waiting" {
		t.Fatalf("the waiting session was blocked by the running session: %+v, %v", claim, err)
	}
	if err := repo.Conversations.CompleteStep(ctx, "running", "test-worker", run.Completion{Status: run.Succeeded, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	t.Run("idle after every turn is claimed", assertIdle)
}

func TestClaimStepRechecksEligibilityAfterRead(t *testing.T) {
	dbtest.SkipUnlessSQLite(t, "the read pool probe is SQLite specific")
	ctx := t.Context()
	repo, err := Open(ctx, dbtest.DSNNamed(t, "queue-race"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	seedAccounts(t, repo, "owner")
	now := time.Now().UTC()
	for _, id := range []string{"first", "second"} {
		newSession(t, repo, "owner", id)
		item := run.Run{ID: id, OwnerID: "owner", SessionID: id, Status: run.Queued, CreatedAt: now, UpdatedAt: now}
		if _, err := repo.Conversations.Enqueue(ctx, item, "", false); err != nil {
			t.Fatal(err)
		}
	}
	writer, err := repo.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	tx := repo.db.WithContext(ctx).Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	if err := tx.Model(&row{}).Where("id = ?", "first").UpdateColumns(map[string]any{
		"status": run.Running, "lease_owner": "other-worker", "lease_expires_at": now.Add(time.Hour),
	}).Error; err != nil {
		t.Fatal(err)
	}
	before := writer.Stats().WaitCount
	limit, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	type claimResult struct {
		turn *run.Run
		err  error
	}
	result := make(chan claimResult, 1)
	go func() {
		turn, err := repo.Conversations.ClaimStep(limit, "", "test-worker", now, time.Hour)
		result <- claimResult{turn, err}
	}()
	// The read probe sees two queued turns in independent sessions, so it sends
	// the claim to the writer. The writer then waits for the open transaction.
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for writer.Stats().WaitCount == before {
		select {
		case <-tick.C:
		case got := <-result:
			t.Fatalf("claim did not wait for the writer: %+v, %v", got.turn, got.err)
		case <-limit.Done():
			t.Fatal("claim did not reach the writer pool")
		}
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	got := <-result
	// The first turn is still open in its own session, so the claim selects the
	// second session. Independent sessions never wait for each other.
	if got.err != nil || got.turn == nil || got.turn.ID != "second" {
		t.Fatalf("expected the independent session to be claimable: %+v, %v", got.turn, got.err)
	}
}

func TestClaimStepDefersAttachmentReads(t *testing.T) {
	ctx := t.Context()
	repo, err := Open(ctx, dbtest.DSNNamed(t, "claim"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	seedAccounts(t, repo, "owner", "other")
	newSession(t, repo, "owner", "session")
	newSession(t, repo, "other", "other-session")
	now := time.Now().UTC()
	image := run.Image{Name: "fixture.png", MediaType: "image/png", Data: "iVBORw0KGgo="}
	item := run.Run{
		ID: "turn", OwnerID: "owner", SessionID: "session", Status: run.Queued, CreatedAt: now, UpdatedAt: now,
		Payload: run.Payload{Images: []run.Image{image}},
	}
	if _, err := repo.Conversations.Enqueue(ctx, item, "", false); err != nil {
		t.Fatal(err)
	}
	if err := repo.db.WithContext(ctx).Model(&runAttachmentRow{}).Where("turn_id = ?", item.ID).UpdateColumn("position", 1).Error; err != nil {
		t.Fatal(err)
	}
	claimed, err := repo.Conversations.ClaimStep(ctx, "", "test-worker", now.Add(time.Second), time.Hour)
	if err != nil || claimed == nil || claimed.ID != item.ID || claimed.Status != run.Running {
		t.Fatalf("attachment content interfered with claiming the turn: %+v, %v", claimed, err)
	}
	metadata := image
	metadata.Data = ""
	if !slices.Equal(claimed.Payload.Images, []run.Image{metadata}) {
		t.Fatalf("claim must retain only image metadata: %+v", claimed.Payload.Images)
	}
	if _, err := repo.Conversations.LoadTurnImages(ctx, *claimed); err == nil {
		t.Fatal("accepted an invalid image position")
	}
	other := run.Run{
		ID: "other-turn", OwnerID: "other", SessionID: "other-session", Status: run.Queued, CreatedAt: now, UpdatedAt: now,
	}
	if _, err := repo.Conversations.Enqueue(ctx, other, "", false); err != nil {
		t.Fatal(err)
	}
	next, err := repo.Conversations.ClaimStep(ctx, "", "test-worker", now.Add(2*time.Second), time.Hour)
	if err != nil || next == nil || next.ID != other.ID {
		t.Fatalf("damaged attachment blocked another account's queue: %+v, %v", next, err)
	}
	if err := repo.db.WithContext(ctx).Model(&runAttachmentRow{}).Where("turn_id = ?", item.ID).UpdateColumn("position", 0).Error; err != nil {
		t.Fatal(err)
	}
	foreign := *claimed
	foreign.OwnerID = "other"
	if images, err := repo.Conversations.LoadTurnImages(ctx, foreign); err == nil || len(images) != 0 {
		t.Fatalf("loaded attachments for another account: %+v, %v", images, err)
	}
	images, err := repo.Conversations.LoadTurnImages(ctx, *claimed)
	if err != nil || !slices.Equal(images, []run.Image{image}) || claimed.Payload.Images[0].Data != "" {
		t.Fatalf("load images without changing the claimed turn: %+v, %v", images, err)
	}
}

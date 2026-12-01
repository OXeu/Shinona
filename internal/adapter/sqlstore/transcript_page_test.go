package sqlstore

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/timing"
)

func TestTranscriptPageAndSyncShareTheByteBudget(t *testing.T) {
	ctx := t.Context()
	repo, err := Open(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	const owner, session = "owner", "session"
	seedAccounts(t, repo, owner)
	newSession(t, repo, owner, session)
	now := time.Now().UTC()
	chunk := strings.Repeat("输出", 400_000)
	rows := []row{
		{ID: "first", Output: "first"},
		{ID: "wide", Output: chunk},
		{ID: "oversized", Output: chunk + chunk},
		{ID: "long-tool", Parts: []run.TurnPart{{Kind: "tool", Output: chunk}}},
		{ID: "running", Payload: run.Payload{Options: run.Options{Model: "latest-model"}}},
	}
	for i := range rows {
		rows[i].OwnerID, rows[i].SessionID, rows[i].Sequence = owner, session, i+1
		rows[i].Status, rows[i].CreatedAt, rows[i].UpdatedAt = run.Succeeded, now, now
	}
	rows[4].Status = run.Running
	if err := repo.db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	before := 0
	for _, want := range []struct {
		ids  []string
		next int
	}{
		{[]string{"long-tool", "running"}, 4},
		{[]string{"oversized"}, 3},
		{[]string{"first", "wide"}, 0},
	} {
		page, err := repo.Conversations.TranscriptPage(ctx, owner, session, before)
		if err != nil || page == nil {
			t.Fatalf("load page before %d: %v", before, err)
		}
		var ids []string
		for _, turn := range page.Turns {
			ids = append(ids, turn.ID)
		}
		if !slices.Equal(ids, want.ids) || page.NextBeforeSequence != want.next {
			t.Fatalf("page before %d contains %v with cursor %d, want %v with cursor %d",
				before, ids, page.NextBeforeSequence, want.ids, want.next)
		}
		if before == 4 && page.Turns[0].Output != chunk+chunk {
			t.Fatal("pagination truncated a large single turn")
		}
		before = page.NextBeforeSequence
	}
	known := map[string]run.TurnVersion{"long-tool": {ID: "long-tool", Status: run.Succeeded, UpdatedAt: now}}
	update, err := repo.Conversations.TranscriptUpdate(ctx, owner, session, run.TranscriptUpdateQuery{Known: known})
	if err != nil || update == nil {
		t.Fatalf("load transcript update: %v", err)
	}
	if len(update.Versions) != 2 || update.Versions[0].ID != "long-tool" || update.Versions[1].ID != "running" ||
		len(update.ChangedTurns) != 1 || update.ChangedTurns[0].ID != "running" || update.NextBeforeSequence != 4 ||
		update.LastOptions == nil || update.LastOptions.Model != "latest-model" {
		t.Fatalf("transcript update has mismatched metadata: %v, %d changes, cursor %d, options %v",
			update.Versions, len(update.ChangedTurns), update.NextBeforeSequence, update.LastOptions)
	}
}

func TestTranscriptUpdateReadsChangedTurnsAndKeepsPageMetadata(t *testing.T) {
	ctx := t.Context()
	repo, err := Open(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	const owner, session = "owner", "session"
	seedAccounts(t, repo, owner)
	newSession(t, repo, owner, session)
	now := time.Now().UTC()
	known := make(map[string]run.TurnVersion)
	const count = run.TranscriptPageSize + 2
	for i := range count {
		id := fmt.Sprintf("turn-%02d", i+1)
		status := run.Succeeded
		if i == count-1 {
			status = run.Running
		}
		task := run.Run{ID: id, OwnerID: owner, SessionID: session, Status: status, CreatedAt: now, UpdatedAt: now,
			Payload: run.Payload{Options: run.Options{Model: id}}}
		if _, err := repo.Conversations.Enqueue(ctx, task, "Fixture", false); err != nil {
			t.Fatal(err)
		}
		known[id] = run.TurnVersion{ID: id, Status: status, UpdatedAt: now}
	}
	// A known completed row must not be decoded when building the delta.
	if err := repo.db.Exec(`UPDATE runs SET parts = 'invalid json' WHERE id = 'turn-03'`).Error; err != nil {
		t.Fatal(err)
	}
	last := fmt.Sprintf("turn-%02d", count)
	update, err := repo.Conversations.TranscriptUpdate(ctx, owner, session, run.TranscriptUpdateQuery{Known: known})
	if err != nil || update == nil || len(update.ChangedTurns) != 1 || update.ChangedTurns[0].ID != last ||
		update.LastOptions == nil || update.LastOptions.Model != last {
		t.Fatalf("expected only the live turn and the head options: %+v, %v", update, err)
	}
	if len(update.Versions) != run.TranscriptPageSize || update.Versions[0].ID != "turn-03" || update.NextBeforeSequence != 3 {
		t.Fatalf("wrong page metadata: %+v", update)
	}
	// Matching SkipRunningRevision omits the unchanged running turn.
	skipped, err := repo.Conversations.TranscriptUpdate(ctx, owner, session, run.TranscriptUpdateQuery{
		Known: known, SkipRunningRevision: (run.Run{ID: last}).DatabaseRevision(),
	})
	if err != nil || skipped == nil || len(skipped.ChangedTurns) != 0 ||
		skipped.LastOptions == nil || skipped.LastOptions.Model != last {
		t.Fatalf("expected SkipRunningRevision to omit unchanged running turn: %+v, %v", skipped, err)
	}
	// A mismatched SkipRunningRevision still loads the running turn.
	unmatched, err := repo.Conversations.TranscriptUpdate(ctx, owner, session, run.TranscriptUpdateQuery{
		Known: known, SkipRunningRevision: "other",
	})
	if err != nil || unmatched == nil || len(unmatched.ChangedTurns) != 1 || unmatched.ChangedTurns[0].ID != last {
		t.Fatalf("expected mismatched SkipRunningRevision to include running turn: %+v, %v", unmatched, err)
	}
	// Completing the turn invalidates SkipRunningRevision because the durable status changed.
	if err := repo.db.Exec(`UPDATE runs SET status = 'SUCCEEDED' WHERE session_id = ? AND status = 'RUNNING'`, session).Error; err != nil {
		t.Fatal(err)
	}
	completed, err := repo.Conversations.TranscriptUpdate(ctx, owner, session, run.TranscriptUpdateQuery{
		Known: known, SkipRunningRevision: (run.Run{ID: last}).DatabaseRevision(),
	})
	if err != nil || completed == nil || len(completed.ChangedTurns) != 1 || completed.ChangedTurns[0].Status != run.Succeeded {
		t.Fatalf("completed turn must be returned even with SkipRunningRevision: %+v, %v", completed, err)
	}
	known[last] = run.TurnVersion{ID: last, Status: run.Succeeded, UpdatedAt: now}
	update, err = repo.Conversations.TranscriptUpdate(ctx, owner, session, run.TranscriptUpdateQuery{Known: known})
	if err != nil || update == nil || len(update.ChangedTurns) != 0 || update.LastOptions == nil || update.LastOptions.Model != last {
		t.Fatalf("unchanged head still needs its model options: %+v, %v", update, err)
	}
	if update, err := repo.Conversations.TranscriptUpdate(ctx, "another", session, run.TranscriptUpdateQuery{Known: known}); update != nil || err != nil {
		t.Fatalf("another account observed an update: %+v, %v", update, err)
	}
	if err := repo.db.Model(&row{}).Where("id = ?", "turn-03").UpdateColumn("parts", "[]").Error; err != nil {
		t.Fatal(err)
	}
}

func TestTranscriptPageSequence(t *testing.T) {
	ctx := t.Context()
	repo, err := Open(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	const owner, session = "owner", "session"
	seedAccounts(t, repo, owner)
	now := time.Now().UTC()
	if err := repo.Conversations.CreateSession(ctx, run.Session{ID: session, OwnerID: owner, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for sequence := range 65 {
		item, err := repo.Conversations.Enqueue(ctx, run.Run{
			ID: fmt.Sprintf("turn-%d", sequence+1), OwnerID: owner, SessionID: session,
			Status: run.Queued, CreatedAt: now, UpdatedAt: now,
		}, "Fixture", false)
		if err != nil {
			t.Fatal(err)
		}
		if claimed, err := repo.Conversations.ClaimStep(ctx, "", "test-worker", now, time.Hour); err != nil || claimed == nil || claimed.ID != item.ID {
			t.Fatalf("claim turn %s: %v, %v", item.ID, claimed, err)
		}
		if err := repo.Conversations.CompleteStep(ctx, item.ID, "test-worker", run.Completion{Status: run.Succeeded, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}

	check := func(before, first, last, next int) *run.Transcript {
		t.Helper()
		page, err := repo.Conversations.TranscriptPage(ctx, owner, session, before)
		if err != nil || page == nil {
			t.Fatalf("get page before %d: %v", before, err)
		}
		if len(page.Turns) != last-first+1 || page.NextBeforeSequence != next {
			t.Fatalf("before %d: got %d turns, next = %d", before, len(page.Turns), page.NextBeforeSequence)
		}
		for i, turn := range page.Turns {
			if turn.Sequence != first+i {
				t.Fatalf("turn %d: got sequence %d, want %d", i, turn.Sequence, first+i)
			}
		}
		return page
	}
	latest := check(0, 36, 65, 36)
	if latest.Session.TurnCount != 65 {
		t.Fatalf("total turn count: %d", latest.Session.TurnCount)
	}
	check(0, 36, 65, 36)
	if _, err := repo.Conversations.Enqueue(ctx, run.Run{
		ID: "appended", OwnerID: owner, SessionID: session, Status: run.Queued,
		CreatedAt: now, UpdatedAt: now,
	}, "", false); err != nil {
		t.Fatal(err)
	}
	older := check(latest.NextBeforeSequence, 6, 35, 6)
	check(older.NextBeforeSequence, 1, 5, 0)
	check(0, 37, 66, 37)
	check(31, 1, 30, 0)
	if err := repo.Conversations.RequestStop(ctx, owner, session, "appended", now); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Conversations.RevertTurn(ctx, owner, session, older.Turns[0].ID, "appended", now); err != nil {
		t.Fatal(err)
	}
	check(0, 1, 5, 0)
	if page, err := repo.Conversations.TranscriptPage(ctx, "other-owner", session, 36); err != nil || page != nil {
		t.Fatalf("cursor must not expose another owner's session: %v, %v", page, err)
	}
}

func TestTranscriptStateRecordsOneQuery(t *testing.T) {
	db := runtimeSessions(t, "idle")
	ctx, recorder := timing.WithRecorder(t.Context())
	state, err := db.Conversations.TranscriptState(ctx, runtimeOwner, "idle")
	if state == nil || err != nil {
		t.Fatalf("transcript state = %+v, %v", state, err)
	}
	assertOneTranscriptDBCall(t, db, recorder)
}

func assertOneTranscriptDBCall(t *testing.T, db *Database, recorder *timing.Recorder) {
	t.Helper()
	if metrics := recorder.Metrics(); len(metrics) != 1 || metrics[0].Name != engineOf(db.db) || metrics[0].Calls != 1 {
		t.Fatalf("expected one query, got %+v", metrics)
	}
}

func TestTranscriptRevisionUsesEarliestVisibleRunningTurn(t *testing.T) {
	db := runtimeSessions(t, "ordered")
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	rows := []row{
		{ID: "z", Sequence: 1, LiveRevision: 2, Status: run.Running},
		{ID: "a", Sequence: 1, LiveRevision: 3, Status: run.Running},
		{ID: "latest", Sequence: 2, Status: run.Queued},
	}
	for i := range rows {
		rows[i].OwnerID, rows[i].SessionID = runtimeOwner, "ordered"
		rows[i].CreatedAt, rows[i].UpdatedAt = now, now
	}
	if err := db.db.Create(rows).Error; err != nil {
		t.Fatal(err)
	}
	_, revision, err := db.Conversations.RunningTurnState(ctx, runtimeOwner, "ordered")
	if err != nil || revision != "db:a:3" {
		t.Fatalf("running state revision = %q, %v", revision, err)
	}
	page, err := db.Conversations.TranscriptPage(ctx, runtimeOwner, "ordered", 0)
	if err != nil || page == nil || page.RunningRevision != revision {
		t.Fatalf("page running state = %+v, %v", page, err)
	}
	known := make(map[string]run.TurnVersion, len(page.Turns))
	for _, turn := range page.Turns {
		known[turn.ID] = run.TurnVersion{ID: turn.ID, UpdatedAt: turn.UpdatedAt, Status: turn.Status}
	}
	update, err := db.Conversations.TranscriptUpdate(ctx, runtimeOwner, "ordered", run.TranscriptUpdateQuery{
		Known: known, SkipRunningRevision: revision,
	})
	if err != nil || update == nil || update.RunningRevision != revision ||
		len(update.ChangedTurns) != 1 || update.ChangedTurns[0].ID != "z" {
		t.Fatalf("sync with known running revision = %+v, %v", update, err)
	}
}

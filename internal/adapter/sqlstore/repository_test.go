package sqlstore

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
)

func seedAccounts(t testing.TB, repo *Database, owners ...string) {
	t.Helper()
	for _, owner := range owners {
		user := auth.User{ID: owner, Email: owner + "@example.test"}
		if _, err := repo.Accounts.OAuthUser(t.Context(), auth.Identity{Issuer: "https://fixture.example.test", Subject: user.ID, Email: user.Email}, user.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSessionCacheObservesOtherRepositoryWrites(t *testing.T) {
	ctx := t.Context()
	filename := dbtest.DSNNamed(t, "shinona")
	open := func() *Database {
		t.Helper()
		repo, err := Open(ctx, filename)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = repo.Close() })
		return repo
	}
	repo, other := open(), open()
	user := auth.User{ID: "cached-user", Email: "cached@example.test"}
	now := time.Now().UTC()
	identity := auth.Identity{Issuer: "https://fixture.example.test", Subject: user.ID, Email: user.Email}
	if _, err := repo.Accounts.OAuthUser(ctx, identity, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.Accounts.SaveOAuthSession(ctx, "session-key", user.ID, identity, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	assertAdmin := func(at time.Time, want bool) {
		t.Helper()
		account, err := repo.Accounts.SessionUser(ctx, "session-key", at)
		if err != nil || account == nil || account.ID != user.ID || account.Admin != want {
			t.Fatalf("unexpected account privileges: %+v, %v", account, err)
		}
	}
	assertAdmin(now, true)
	if _, _, ok := repo.Accounts.sessions.get("session-key", now); !ok {
		t.Fatal("expected the successful session lookup to populate the cache")
	}
	if account, err := repo.Accounts.SessionUser(ctx, "session-key", now.Add(time.Hour)); err != nil || account != nil {
		t.Fatalf("expired credential resolved to %+v, %v", account, err)
	}
	if err := other.Accounts.SetAdmin(ctx, user.ID, false); err != nil {
		t.Fatal(err)
	}
	assertAdmin(now.Add(sessionCacheTTL), false)
	if err := other.Accounts.DeleteSession(ctx, "session-key"); err != nil {
		t.Fatal(err)
	}
	if account, err := repo.Accounts.SessionUser(ctx, "session-key", now.Add(2*sessionCacheTTL)); err != nil || account != nil {
		t.Fatalf("revoked credential resolved to %+v, %v", account, err)
	}
}

func TestSessionCacheInvalidatesOnlyTheAffectedAccountOrSession(t *testing.T) {
	repo, err := Open(t.Context(), dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	now := time.Now()
	for _, owner := range []string{"alice", "bob"} {
		user := auth.User{ID: owner, Email: owner + "@example.test"}
		identity := auth.Identity{Issuer: "https://fixture.example.test", Subject: user.ID, Email: user.Email}
		if _, err := repo.Accounts.OAuthUser(t.Context(), identity, user.ID); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{owner + "-first", owner + "-second"} {
			if err := repo.Accounts.SaveOAuthSession(t.Context(), key, owner, identity, now.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if signedIn, err := repo.Accounts.SessionUser(t.Context(), key, now); err != nil || signedIn == nil {
				t.Fatalf("authenticate %s: %+v, %v", owner, signedIn, err)
			}
		}
	}
	if err := repo.Accounts.DeleteSession(t.Context(), "alice-first"); err != nil {
		t.Fatal(err)
	}
	if signedIn, err := repo.Accounts.SessionUser(t.Context(), "alice-first", now); err != nil || signedIn != nil {
		t.Fatalf("revoked token authenticated: %+v, %v", signedIn, err)
	}
	if _, _, hit := repo.Accounts.sessions.get("alice-second", now); !hit {
		t.Fatal("revoking one token invalidated the account's other token")
	}
	if err := repo.Accounts.SetAdmin(t.Context(), "alice", false); err != nil {
		t.Fatal(err)
	}
	if signedIn, err := repo.Accounts.SessionUser(t.Context(), "alice-second", now); err != nil || signedIn == nil || signedIn.Admin {
		t.Fatalf("account permissions were not invalidated: %+v, %v", signedIn, err)
	}
	if _, _, hit := repo.Accounts.sessions.get("bob-first", now); !hit {
		t.Fatal("another account lost its cached authentication")
	}
}

func TestHistoryScopesEarlierTurnsAndSkipsCancelledQueueItems(t *testing.T) {
	ctx := t.Context()
	repo, err := Open(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	seedAccounts(t, repo, "owner", "other")
	newSession(t, repo, "owner", "session")
	newSession(t, repo, "owner", "other")
	newSession(t, repo, "other", "other-session")
	started := time.Now().UTC()
	rows := []row{
		{ID: "ok", OwnerID: "owner", SessionID: "session", Sequence: 1, Status: run.Succeeded, Prompt: "initial", Output: "reply"},
		{ID: "failed", OwnerID: "owner", SessionID: "session", Sequence: 2, Status: run.Failed, Prompt: "failed prompt"},
		{ID: "cancelled", OwnerID: "owner", SessionID: "session", Sequence: 3, Status: run.Stopped, Prompt: "cancelled in queue"},
		{ID: "stopped", OwnerID: "owner", SessionID: "session", Sequence: 4, Status: run.Stopped, StartedAt: &started, Prompt: "stopped while running"},
		{ID: "current", OwnerID: "owner", SessionID: "session", Sequence: 5, Status: run.Running, Prompt: "current prompt"},
		{ID: "other-session", OwnerID: "owner", SessionID: "other", Sequence: 4, Status: run.Failed, Prompt: "from another session"},
		{ID: "other-owner", OwnerID: "other", SessionID: "other-session", Sequence: 4, Status: run.Stopped, StartedAt: &started, Prompt: "from another account"},
	}
	if err := repo.db.WithContext(ctx).Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	history, err := repo.Conversations.History(ctx, run.Run(rows[4]), 3)
	if err != nil {
		t.Fatal(err)
	}
	prompts := make([]string, len(history))
	for i, exchange := range history {
		prompts[i] = exchange.Prompt
	}
	if !slices.Equal(prompts, []string{"initial", "failed prompt", "stopped while running"}) || history[0].Output != "reply" {
		t.Fatalf("unexpected model history: %+v", history)
	}
}

func TestDelayedCompletionPreservesNewerSessionActivity(t *testing.T) {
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
	finished := now.Add(time.Second)
	queuedAt := now.Add(2 * time.Second)
	for _, item := range []run.Run{
		{ID: "finishing", OwnerID: owner, SessionID: session, Status: run.Queued, CreatedAt: now, UpdatedAt: now},
		{ID: "queued", OwnerID: owner, SessionID: session, Status: run.Queued, CreatedAt: queuedAt, UpdatedAt: queuedAt},
	} {
		if _, err := repo.Conversations.Enqueue(ctx, item, "", true); err != nil {
			t.Fatal(err)
		}
	}
	claimRuntimeTurn(t, repo.Conversations, "finishing", "test-worker", now, time.Hour)
	completion := run.Completion{Status: run.Succeeded, UpdatedAt: finished, Result: run.Result{Output: "done"}}
	if err := repo.Conversations.CompleteStep(ctx, "finishing", "test-worker", completion); err != nil {
		t.Fatal(err)
	}
	list, err := repo.Conversations.SessionListSnapshot(ctx, owner, nil, 1)
	items := list.Sessions
	if err != nil || len(items) != 1 || !run.SameInstant(items[0].UpdatedAt, queuedAt) || !items[0].Active {
		t.Fatalf("completion changed more recent session activity: %+v, %v", items, err)
	}
	var stored row
	if err := repo.read.WithContext(ctx).First(&stored, "id = ?", "finishing").Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != run.Succeeded || !run.SameInstant(stored.UpdatedAt, finished) || stored.Output != "done" {
		t.Fatalf("unexpected persisted completion: %+v", stored)
	}
}

func TestHistoryReleasesSnapshotBeforeLoadingAttachments(t *testing.T) {
	ctx := t.Context()
	repo, err := Open(ctx, dbtest.DSNNamed(t, "history"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	seedAccounts(t, repo, "owner")
	newSession(t, repo, "owner", "session")
	now := time.Now().UTC()
	image := run.Image{Name: "photo.png", MediaType: "image/png", Data: "aW1hZ2U="}
	const historyTurns = attachmentBatchTurns + 1
	for index := range historyTurns {
		stored := run.Run{
			ID: fmt.Sprintf("saved-%d", index), OwnerID: "owner", SessionID: "session",
			Status: run.Succeeded, CreatedAt: now, UpdatedAt: now, Payload: run.Payload{Images: []run.Image{image}},
		}
		if _, err := repo.Conversations.Enqueue(ctx, stored, "", false); err != nil {
			t.Fatal(err)
		}
	}
	var loads int
	var removeTurn bool
	err = repo.read.Callback().Query().Before("gorm:query").Register("test:history-image-read", func(db *gorm.DB) {
		if db.Statement.Table == "run_attachments" {
			loads++
			if _, inTransaction := db.Statement.ConnPool.(*sql.Tx); inTransaction {
				t.Error("history still holds a read transaction while loading attachments")
			}
			if removeTurn {
				removeTurn = false
				if err := repo.db.WithContext(ctx).Delete(&row{}, "id = ?", "saved-0").Error; err != nil {
					t.Fatal(err)
				}
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	current := run.Run{OwnerID: "owner", SessionID: "session", Sequence: historyTurns + 1}
	history, err := repo.Conversations.History(ctx, current, 0)
	if err != nil || loads != 2 || len(history) != historyTurns {
		t.Fatalf("loaded %d history turns in %d attachment batches: %v", len(history), loads, err)
	}
	for _, exchange := range history {
		if !slices.Equal(exchange.Images, []run.Image{image}) {
			t.Fatalf("expected the original historical image: %+v", exchange.Images)
		}
	}
	removeTurn = true
	if history, err := repo.Conversations.History(ctx, current, 0); err == nil || len(history) != 0 {
		t.Fatalf("returned incomplete history after the turn was deleted: %+v, %v", history, err)
	}
}

func TestHistoryStartsAtLatestEligibleCompaction(t *testing.T) {
	ctx := t.Context()
	repo, err := Open(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	seedAccounts(t, repo, "owner", "other")
	newSession(t, repo, "owner", "session")
	newSession(t, repo, "other", "other-session")
	reverted := time.Now().UTC()
	checkpoint := []byte(`[{"role":"user","content":"Compacted history"}]`)
	payload := run.Payload{Images: []run.Image{{Name: "photo.png", MediaType: "image/png"}}}
	rows := []row{
		{ID: "old", OwnerID: "owner", SessionID: "session", Sequence: 1, Status: run.Succeeded, Prompt: "old"},
		{ID: "compact", OwnerID: "owner", SessionID: "session", Sequence: 2, Status: run.Running, LeaseOwner: "test-worker", Prompt: "compacted", Payload: payload},
		{ID: "failed", OwnerID: "owner", SessionID: "session", Sequence: 3, Status: run.Failed, CompactedContext: checkpoint},
		{ID: "retry", OwnerID: "owner", SessionID: "session", Sequence: 4, RetryOf: "failed", Status: run.Succeeded, Prompt: "retry", Payload: payload},
		{ID: "reverted", OwnerID: "owner", SessionID: "session", Sequence: 5, Status: run.Succeeded, RevertedAt: &reverted, CompactedContext: checkpoint},
		{ID: "other", OwnerID: "other", SessionID: "other-session", Sequence: 5, Status: run.Succeeded, CompactedContext: checkpoint},
		{ID: "empty", OwnerID: "owner", SessionID: "session", Sequence: 6, Status: run.Succeeded, Prompt: "later", CompactedContext: []byte{}},
	}
	if err := repo.db.WithContext(ctx).Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"compact", "retry"} {
		if err := repo.db.Create(&runAttachmentRow{TurnID: id, Position: 0, Content: []byte("photo")}).Error; err != nil {
			t.Fatal(err)
		}
	}
	result := run.Result{CompactedContext: checkpoint, AgentMessages: []byte(`[{"role":"assistant","content":"original"}]`)}
	if err := repo.Conversations.CompleteStep(ctx, "compact", "test-worker", run.Completion{Result: result, Status: run.Succeeded, UpdatedAt: reverted}); err != nil {
		t.Fatal(err)
	}
	history, err := repo.Conversations.History(ctx, run.Run{OwnerID: "owner", SessionID: "session", Sequence: 7}, 0)
	if err != nil || len(history) != 3 || history[0].Prompt != "compacted" ||
		!slices.Equal(history[0].CompactedContext, checkpoint) || history[1].Prompt != "retry" || history[2].Prompt != "later" {
		t.Fatalf("expected the current branch's checkpoint and later messages: %+v, %v", history, err)
	}
	if len(history[0].Images) != 0 || len(history[0].AgentMessages) != 0 {
		t.Fatal("loading a checkpoint fetched content already replaced by that checkpoint")
	}
	if len(history[1].Images) != 1 || history[1].Images[0].Data != "cGhvdG8=" {
		t.Fatalf("the later turn did not replay its original attachment: %+v", history[1].Images)
	}
}

func TestSessionActionsAndUnreadTransitions(t *testing.T) {
	ctx := t.Context()
	repo, err := Open(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := repo.Close(); err != nil {
			t.Error(err)
		}
	}()

	now := time.Now().UTC()
	seedAccounts(t, repo, "alice", "bob")
	entry := run.Session{ID: "work", OwnerID: "alice", Title: "New session", CreatedAt: now, UpdatedAt: now}
	if err := repo.Conversations.CreateSession(ctx, entry); err != nil {
		t.Fatal(err)
	}
	title, pinned := "Workbench", true
	if _, err := repo.Conversations.UpdateSession(ctx, "bob", entry.ID, run.SessionChanges{Title: &title}); !errors.Is(err, run.ErrSession) {
		t.Fatalf("cross-account rename: %v", err)
	}
	if _, err := repo.Conversations.UpdateSession(ctx, "alice", entry.ID, run.SessionChanges{Title: &title, Pinned: &pinned}); err != nil {
		t.Fatal(err)
	}
	turn := run.Run{
		ID: "turn", OwnerID: "alice", SessionID: entry.ID, Prompt: "First prompt",
		Status: run.Queued, CreatedAt: now, UpdatedAt: now,
	}
	if _, err := repo.Conversations.Enqueue(ctx, turn, "Automatic title", false); err != nil {
		t.Fatal(err)
	}
	assertSessionFlags(t, repo, true, false)
	if err := repo.Conversations.ArchiveSession(ctx, "alice", entry.ID, now); !errors.Is(err, run.ErrActiveRun) {
		t.Fatalf("archive while active: %v", err)
	}
	if err := repo.Conversations.MarkSessionRead(ctx, "alice", entry.ID, 1, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Conversations.ClaimStep(ctx, "", "test-worker", now, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := repo.Conversations.CompleteStep(ctx, turn.ID, "test-worker", run.Completion{Status: run.Succeeded, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	assertSessionFlags(t, repo, false, true)
	if err := repo.Conversations.MarkSessionRead(ctx, "bob", entry.ID, 1, ""); err != nil {
		t.Fatal(err)
	}
	assertSessionFlags(t, repo, false, true)
	if err := repo.Conversations.MarkSessionRead(ctx, "alice", entry.ID, 1, ""); err != nil {
		t.Fatal(err)
	}
	assertSessionFlags(t, repo, false, false)
	if err := repo.Conversations.ArchiveSession(ctx, "alice", entry.ID, now); err != nil {
		t.Fatal(err)
	}
	if session, err := repo.Conversations.Transcript(ctx, "alice", entry.ID, 10); err != nil || session != nil {
		t.Fatalf("archived session still accessible: %+v, %v", session, err)
	}
	var count int64
	if err := repo.db.WithContext(ctx).Model(&row{}).Where("id = ?", turn.ID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("archive did not retain the turn: count=%d, %v", count, err)
	}
}

func assertSessionFlags(t *testing.T, repo *Database, active, unread bool) {
	t.Helper()
	list, err := repo.Conversations.SessionListSnapshot(t.Context(), "alice", nil, 10)
	sessions := list.Sessions
	if err != nil || len(sessions) != 1 || !sessions[0].Pinned || sessions[0].Title != "Workbench" ||
		sessions[0].Active != active || sessions[0].Unread != unread {
		t.Fatalf("expected active=%v unread=%v, got %+v and %v", active, unread, sessions, err)
	}
}

package sqlstore

import (
	"context"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
)

const fullRunByteCount = `COALESCE(OCTET_LENGTH(prompt), 0) + COALESCE(OCTET_LENGTH(output), 0)
	+ COALESCE(OCTET_LENGTH(parts), 0) + COALESCE(OCTET_LENGTH(steering), 0) + COALESCE(OCTET_LENGTH(payload), 0)
	+ COALESCE(OCTET_LENGTH(token_usage), 0) + COALESCE(OCTET_LENGTH(live_context), 0)`

func assertStoredRunBytes(t *testing.T, db *Database, id, transition string) {
	t.Helper()
	var got, want int64
	err := db.read.WithContext(t.Context()).Raw(`SELECT COALESCE(stored_bytes, -1), `+fullRunByteCount+` FROM runs WHERE id = ?`, id).
		Row().Scan(&got, &want)
	if err != nil {
		t.Fatalf("%s: read byte count for %s: %v", transition, id, err)
	}
	if got != want {
		t.Errorf("%s: stored_bytes for %s = %d, want %d", transition, id, got, want)
	}
}

func TestRunStoredBytesAcrossLifecycle(t *testing.T) {
	db := runtimeSessions(t, "session")
	repo, ctx := db.Conversations, t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	item := appendRuntimeTurn(t, repo, "session", "初回", now, run.Payload{Options: run.Options{Model: "模型"}})
	check := func(label string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		assertStoredRunBytes(t, db, item.ID, label)
	}
	check("append", nil)
	claimRuntimeTurn(t, repo, item.ID, "first-worker", now, time.Second)
	check("claim", nil)
	checkpoint := run.StepCheckpoint{
		StepIndex: 1, Parts: []run.TurnPart{{Kind: "text", Text: "durable 🌱"}}, TokenUsage: &run.TokenUsage{Input: 42},
	}
	check("checkpoint", repo.SaveStepCheckpoint(ctx, item.ID, "first-worker", checkpoint))
	parts := []run.TurnPart{{Kind: "text", Text: strings.Repeat("未完", 1600)}}
	check("live progress", repo.SaveLiveProgress(ctx, item.ID, "first-worker", parts, run.ContextUsage{Tokens: 20, Window: 50}))
	claimRuntimeTurn(t, repo, item.ID, "second-worker", now.Add(2*time.Second), time.Minute)
	check("resume checkpoint", nil)
	check("clear progress", repo.SaveLiveProgress(ctx, item.ID, "second-worker", nil, run.ContextUsage{}))
	check("restore progress", repo.SaveLiveProgress(ctx, item.ID, "second-worker", parts, run.ContextUsage{Tokens: 23}))
	result := checkpoint.Result()
	result.Output = "完成 🎉"
	message := run.SteeringMessage{ID: "message", Text: "続けて"}
	check("enqueue steering", repo.EnqueueSteering(ctx, item.OwnerID, item.SessionID, item.ID, message, now.Add(2*time.Second)))
	if _, err := repo.DrainLeasedSteering(ctx, item.ID, "second-worker"); err != nil {
		t.Fatal(err)
	}
	completion := run.Completion{Status: run.Succeeded, UpdatedAt: now.Add(3 * time.Second), Result: result}
	check("complete turn", repo.CompleteStep(ctx, item.ID, "second-worker", completion))

	now = now.Add(4 * time.Second)
	item = appendRuntimeTurn(t, repo, "session", "expire", now, run.Payload{})
	claimRuntimeTurn(t, repo, item.ID, "worker", now, time.Second)
	check("live progress before stop", repo.SaveLiveProgress(ctx, item.ID, "worker", parts, run.ContextUsage{Tokens: 23}))
	check("stop request", repo.RequestStop(ctx, item.OwnerID, item.SessionID, item.ID, now))
	_, err := repo.SweepExpiredLeases(ctx, now.Add(2*time.Second), 1)
	check("expire stopped lease", err)
}

func TestStoredRunBytesMigrationFromVersionFive(t *testing.T) {
	ctx, dsn := t.Context(), dbtest.DSN(t)
	db, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if db != nil {
			_ = db.Close()
		}
	})
	now := time.Now().UTC().Truncate(time.Microsecond)
	if db.db.Migrator().HasColumn("runs", "stored_bytes") {
		if err := db.db.Exec("ALTER TABLE runs DROP COLUMN stored_bytes").Error; err != nil {
			t.Fatal(err)
		}
	}
	if engineOf(db.db) == engineSQLite {
		if err := db.db.Exec("PRAGMA user_version = 5").Error; err != nil {
			t.Fatal(err)
		}
	} else {
		if err := db.db.Exec("DELETE FROM schema_migrations").Error; err != nil {
			t.Fatal(err)
		}
		if err := db.db.Exec("INSERT INTO schema_migrations (version, applied_at) VALUES (5, ?)", now).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.db.Exec(`INSERT INTO runs (id, prompt, output, parts, steering, payload, token_usage, live_context,
		status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"legacy", "旧稿", "answer 🐚", `[{"kind":"text","text":"続き"}]`,
		`[{"id":"old","text":"方向"}]`, `{"options":{"model":"模型"}}`, `{"input":12}`, `{"tokens":12}`,
		run.Succeeded, now, now).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = nil
	reopened, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	assertStoredRunBytes(t, reopened, "legacy", "migrate")
	seedAccounts(t, reopened, runtimeOwner)
	if count, err := reopened.Conversations.AdoptLegacy(ctx, runtimeOwner); err != nil || count != 1 {
		t.Fatalf("adopted %d runs: %v", count, err)
	}
	assertStoredRunBytes(t, reopened, "legacy", "adopt legacy run")
}

type transcriptStatementLog struct {
	logger.Interface
	statements []string
}

func (log *transcriptStatementLog) Trace(_ context.Context, _ time.Time, statement func() (string, int64), _ error) {
	sql, _ := statement()
	log.statements = append(log.statements, strings.ToLower(sql))
}

func TestTranscriptSizeQueriesProjectOnlyStoredBytes(t *testing.T) {
	db := runtimeSessions(t, "session")
	appendRuntimeTurn(t, db.Conversations, "session", "turn", time.Now().UTC(), run.Payload{})
	log := &transcriptStatementLog{Interface: logger.Discard}
	read := db.read.WithContext(t.Context()).Session(&gorm.Session{Logger: log})
	turns := func() *gorm.DB { return conversationTurns(read, runtimeOwner, "session") }
	var stream run.TranscriptStream
	_, _, versionErr := readTranscriptVersions(turns())
	_, exportErr := readExportMetadata(turns, &stream)
	if len(log.statements) < 2 {
		t.Fatalf("missing metadata queries: %v, %v, %v", log.statements, versionErr, exportErr)
	}
	for _, statement := range log.statements[:2] {
		projection, _, _ := strings.Cut(statement, " from ")
		if !strings.Contains(projection, "coalesce(stored_bytes, 0)") {
			t.Errorf("size query does not use the stored byte count: %s", projection)
		}
		for _, field := range []string{"prompt", "output", "parts", "steering", "payload", "token_usage", "live_context"} {
			if strings.Contains(projection, field) {
				t.Errorf("size query reads %s: %s", field, projection)
			}
		}
	}
	if versionErr != nil || exportErr != nil {
		t.Fatalf("read versions: %v, export metadata: %v", versionErr, exportErr)
	}
}

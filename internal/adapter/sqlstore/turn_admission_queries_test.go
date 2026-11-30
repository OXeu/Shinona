package sqlstore

import (
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/timing"
)

func TestEnqueueSQLStatementCount(t *testing.T) {
	db := runtimeSessions(t, "session")
	ctx, recorder := timing.WithRecorder(t.Context())
	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := db.Conversations.Enqueue(ctx, run.Run{
		ID: "turn", OwnerID: runtimeOwner, SessionID: "session", Status: run.Queued,
		Prompt: "first prompt", CreatedAt: now, UpdatedAt: now,
	}, "Session", false); err != nil {
		t.Fatal(err)
	}
	engine := engineOf(db.db)
	for _, metric := range recorder.Metrics() {
		if metric.Name == engine {
			if metric.Calls != 3 {
				t.Errorf("%s enqueue used %d SQL statements, want 3", engine, metric.Calls)
			}
			return
		}
	}
	t.Fatalf("missing %s timing metric", engine)
}

package sqlstore

import (
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
)

// A project is one sandbox, and many sessions can use it at the same time.
// The queue must not let a running turn hold back a turn from another session
// of the same project. This includes the default project.
func TestClaimStepDoesNotSerializeSessionsInOneProject(t *testing.T) {
	for _, project := range []struct {
		name string
		id   string
	}{
		{name: "default project", id: ""},
		{name: "named project", id: "project"},
	} {
		t.Run(project.name, func(t *testing.T) {
			ctx := t.Context()
			repo, err := Open(ctx, dbtest.DSNNamed(t, "queue"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = repo.Close() })
			seedAccounts(t, repo, "owner")
			if project.id != "" {
				if err := repo.Projects.CreateProject(ctx, run.Project{ID: project.id, OwnerID: "owner", Name: "Workspace"}); err != nil {
					t.Fatal(err)
				}
			}
			createSessionInProject(t, repo, "owner", "first", project.id)
			createSessionInProject(t, repo, "owner", "second", project.id)
			now := time.Now().UTC()
			for _, id := range []string{"first", "second"} {
				item := run.Run{ID: id, OwnerID: "owner", SessionID: id, ProjectID: project.id, Sequence: 1, Status: run.Queued, CreatedAt: now, UpdatedAt: now}
				if _, err := repo.Conversations.Enqueue(ctx, item, "", false); err != nil {
					t.Fatal(err)
				}
			}
			claimed := make(map[string]bool)
			for range 2 {
				claim, err := repo.Conversations.ClaimStep(ctx, "", "test-worker", now, time.Hour)
				if err != nil {
					t.Fatal(err)
				}
				if claim == nil {
					t.Fatalf("the second session waited for the first session in the same %s", project.name)
				}
				claimed[claim.ID] = true
			}
			if !claimed["first"] || !claimed["second"] {
				t.Fatalf("expected both sessions to run at the same time: %+v", claimed)
			}
		})
	}
}

// The turn order inside one session still counts. A later turn of the same
// session must wait for the earlier turn, and that wait must not spread to
// other sessions in the same project.
func TestClaimStepKeepsTurnOrderWithinOneSessionOnly(t *testing.T) {
	ctx := t.Context()
	repo, err := Open(ctx, dbtest.DSNNamed(t, "queue-order"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	seedAccounts(t, repo, "owner")
	for _, id := range []string{"first", "second"} {
		createSessionInProject(t, repo, "owner", id, "")
	}
	now := time.Now().UTC()
	items := []run.Run{
		{ID: "first-1", OwnerID: "owner", SessionID: "first", Sequence: 1, Status: run.Queued, CreatedAt: now, UpdatedAt: now},
		{ID: "first-2", OwnerID: "owner", SessionID: "first", Sequence: 2, Status: run.Queued, CreatedAt: now, UpdatedAt: now},
		{ID: "second-1", OwnerID: "owner", SessionID: "second", Sequence: 1, Status: run.Queued, CreatedAt: now, UpdatedAt: now},
	}
	for _, item := range items {
		if _, err := repo.Conversations.Enqueue(ctx, item, "", true); err != nil {
			t.Fatal(err)
		}
	}
	claimed := make([]string, 0, 2)
	for range 2 {
		claim, err := repo.Conversations.ClaimStep(ctx, "", "test-worker", now, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if claim == nil {
			t.Fatal("an independent session was blocked by the queue")
		}
		claimed = append(claimed, claim.ID)
	}
	if !contains(claimed, "first-1") || !contains(claimed, "second-1") {
		t.Fatalf("expected the first turn of each session to run at the same time: %+v", claimed)
	}
	if contains(claimed, "first-2") {
		t.Fatalf("a later turn of the same session ran before the earlier turn finished: %+v", claimed)
	}
	if claim, err := repo.Conversations.ClaimStep(ctx, "", "test-worker", now, time.Hour); err != nil || claim != nil {
		t.Fatalf("expected the later turn to wait for the earlier turn in its session: %+v, %v", claim, err)
	}
}

func createSessionInProject(t *testing.T, repo *Database, owner, id, projectID string) {
	t.Helper()
	now := time.Now().UTC()
	if err := repo.Conversations.CreateSession(t.Context(), run.Session{
		ID: id, OwnerID: owner, ProjectID: projectID, Title: "Session", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

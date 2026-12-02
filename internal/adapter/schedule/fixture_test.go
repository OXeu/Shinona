package schedule

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

const testOwner = "alice"

type testFixture struct {
	service *Service
	db      *sqlstore.Database
	agent   pinagent.Agent
	now     atomic.Int64
	runner  *runnerStub
	cancel  context.CancelFunc
}

func newFixture(t *testing.T) *testFixture {
	t.Helper()
	db, err := sqlstore.Open(t.Context(), dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, owner := range []string{testOwner, "other"} {
		identity := auth.Identity{Issuer: "https://fixture.example.test", Subject: owner, Email: owner + "@example.test"}
		if _, err := db.Accounts.OAuthUser(t.Context(), identity, owner); err != nil {
			t.Fatal(err)
		}
	}
	project := run.Project{ID: "reporting", OwnerID: testOwner, Name: "Reporting"}
	if err := db.Projects.CreateProject(t.Context(), project); err != nil {
		t.Fatal(err)
	}
	agent, err := db.PinAgents.CreatePinAgent(t.Context(), pinagent.Agent{
		ID: "agent", OwnerID: testOwner, SessionID: "main", ProjectID: project.ID, Name: "Automation",
		EnabledPlugins: []string{run.PluginSchedule, run.PluginNotify}, EnabledTools: []string{"read"},
	})
	if err != nil {
		t.Fatal(err)
	}
	lifetime, cancel := context.WithCancel(t.Context())
	f := &testFixture{db: db, agent: agent, runner: &runnerStub{}, cancel: cancel}
	f.now.Store(parseTime(t, "2026-06-01T12:05:00Z").UnixNano())
	f.service = f.newService(lifetime)
	t.Cleanup(func() {
		cancel()
		f.service.Wait()
	})
	return f
}

func (f *testFixture) newService(lifetime context.Context) *Service {
	return &Service{
		Agents: f.db.PinAgents, Schedules: f.db.PinAgents, Runs: f.db.PinAgents,
		Runner: f.runner, Lifetime: lifetime, Now: func() time.Time { return time.Unix(0, f.now.Load()).UTC() },
	}
}

func (f *testFixture) create(t *testing.T, input CreateInput) pinagent.Schedule {
	t.Helper()
	item, err := f.service.Create(t.Context(), testOwner, f.agent.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func (f *testFixture) get(t *testing.T, id string) pinagent.Schedule {
	t.Helper()
	item, err := f.service.Get(t.Context(), testOwner, f.agent.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func (f *testFixture) runs(t *testing.T, id string) []pinagent.ScheduleRun {
	t.Helper()
	items, err := f.service.ListRuns(t.Context(), testOwner, f.agent.ID, id, 10)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func (f *testFixture) setPlugins(t *testing.T, plugins []string) {
	t.Helper()
	if _, err := f.db.PinAgents.UpdatePinAgent(t.Context(), testOwner, f.agent.ID,
		pinagent.AgentDraft{EnabledPlugins: &plugins}); err != nil {
		t.Fatal(err)
	}
}

type runnerStub struct {
	submissions atomic.Int64
	create      func(context.Context, string, string) (run.Session, error)
	submit      func(context.Context, string, string, string, run.SystemMessage, run.Options) error
	wait        func(context.Context, string, string, string) (run.Run, error)
}

func (r *runnerStub) CreateSession(ctx context.Context, owner, project string) (run.Session, error) {
	return r.create(ctx, owner, project)
}

func (r *runnerStub) SubmitSystem(ctx context.Context, owner, session, prompt string,
	message run.SystemMessage, options run.Options,
) (run.Run, error) {
	id := r.submissions.Add(1)
	if r.submit != nil {
		if err := r.submit(ctx, owner, session, prompt, message, options); err != nil {
			return run.Run{}, err
		}
	}
	return run.Run{ID: fmt.Sprintf("turn-%d", id), Status: run.Queued}, nil
}

func (r *runnerStub) WaitRun(ctx context.Context, owner, session, id string) (run.Run, error) {
	if r.wait != nil {
		return r.wait(ctx, owner, session, id)
	}
	return run.Run{ID: id, Status: run.Succeeded, Output: "Report ready"}, nil
}

type notifierFunc func(context.Context, ScheduleOutcome) error

func (notify notifierFunc) NotifyScheduleOutcome(ctx context.Context, outcome ScheduleOutcome) error {
	return notify(ctx, outcome)
}

func cronInput() CreateInput {
	return CreateInput{Name: "Report", Prompt: "Prepare the report", Kind: "cron", CronExpr: "@hourly"}
}

package schedule

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/OXeu/shinona/internal/adapter/demo"
	"github.com/OXeu/shinona/internal/adapter/notify"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

func TestOverlapAndSessionMode(t *testing.T) {
	for _, test := range []struct {
		mode, policy, wantStatus, wantSession string
	}{
		{"main", "skip", "skipped", "main"},
		{"main", "queue", "succeeded", "main"},
		{"isolated", "skip", "succeeded", "isolated-session"},
	} {
		t.Run(test.mode+"/"+test.policy, func(t *testing.T) {
			f := newFixture(t)
			seedMainTurn(t, f)
			input := cronInput()
			input.SessionMode, input.OverlapPolicy = test.mode, test.policy
			item := f.create(t, input)
			f.runner.create = func(_ context.Context, owner, project string) (run.Session, error) {
				if test.mode != "isolated" || owner != testOwner || project != f.agent.ProjectID {
					t.Errorf("unexpected session creation for %s in %s", owner, project)
				}
				return run.Session{ID: "isolated-session"}, nil
			}
			var submittedScheduledRunID string
			f.runner.submit = func(_ context.Context, owner, session, text string, message run.SystemMessage, options run.Options) error {
				if owner != testOwner || session != test.wantSession || text != item.Prompt ||
					message.Kind != "schedule" || message.ScheduleID != item.ID || message.ScheduleName != item.Name {
					t.Errorf("unexpected submission: %s %s %q %+v", owner, session, text, message)
				}
				if !options.Schedule || !options.Notify || !slices.Equal(options.Tools, []string{"read"}) {
					t.Errorf("did not preserve Pin Agent options: %+v", options)
				}
				submittedScheduledRunID = message.ScheduleRunID
				return nil
			}
			f.now.Add(int64(time.Hour))
			assertSwept(t, f.service, 1)
			f.service.Wait()
			records := f.runs(t, item.ID)
			if len(records) != 1 || records[0].SessionID != test.wantSession || records[0].Status != test.wantStatus ||
				records[0].FinishedAt == nil || records[0].Trigger != "scheduled" {
				t.Fatalf("run history = %+v", records)
			}
			if test.wantStatus == "skipped" {
				if f.runner.submissions.Load() != 0 || records[0].RunID != "" {
					t.Fatalf("skipped run was submitted: %+v", records[0])
				}
			} else if f.runner.submissions.Load() != 1 || records[0].ID != submittedScheduledRunID || records[0].RunID == "" {
				t.Fatalf("submitted run was not linked: %+v", records[0])
			}
		})
	}
}

func seedMainTurn(t *testing.T, f *testFixture) {
	t.Helper()
	runner := databaseRunner(f)
	if _, err := runner.SubmitSystem(t.Context(), testOwner, f.agent.SessionID, "Existing work",
		run.SystemMessage{Kind: "notice"}, f.agent.RunOptions()); err != nil {
		t.Fatal(err)
	}
}

func databaseRunner(f *testFixture) *run.Service {
	return run.NewService(f.db.RunStores(), func(context.Context, string, string) (run.Target, error) {
		return run.Target{
			Name: "demo", Provider: demo.Provider{}, ResolveAgent: func(context.Context, string) (run.Agent, error) {
				return demo.Agent{}, nil
			},
		}, nil
	}, func() string { return uuid.New().String() }, &run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
}

func TestScheduleRunWithRunService(t *testing.T) {
	f := newFixture(t)
	f.service.Runner = databaseRunner(f)
	const origin = "https://shinona.example.test"
	notifications := &notify.Service{
		Channels: f.db.PinAgents, Notifications: f.db.PinAgents, Origin: func() string { return origin },
	}
	f.service.Notifier = notifierFunc(func(ctx context.Context, outcome ScheduleOutcome) error {
		return notifications.NotifyScheduleOutcome(ctx, notify.ScheduleOutcomeInput(outcome))
	})
	input := cronInput()
	input.SessionMode, input.Prompt, input.NotifyMode = "isolated", "Summarize <alerts> & activity", "always"
	item := f.create(t, input)
	record, err := f.service.RunNow(t.Context(), testOwner, f.agent.ID, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	turn, err := f.db.Conversations.FindTurn(ctx, testOwner, record.SessionID, record.RunID)
	if err != nil || turn.ProjectID != f.agent.ProjectID || turn.SessionID == f.agent.SessionID || turn.Payload.System == nil {
		t.Fatalf("isolated turn = %+v, %v", turn, err)
	}
	xml := run.FormatSystemMessageXML(turn.Payload.System, turn.Prompt)
	for _, fragment := range []string{
		`type="schedule"`, `schedule_id="` + item.ID + `"`, `schedule_name="Report"`,
		`schedule_run_id="` + record.ID + `"`, "Summarize &lt;alerts&gt; &amp; activity",
	} {
		if !strings.Contains(xml, fragment) {
			t.Errorf("missing %q in %s", fragment, xml)
		}
	}
	now := time.Now().UTC()
	f.now.Store(now.UnixNano())
	claimed, err := f.db.Conversations.ClaimStep(ctx, "", "test-worker", now, time.Hour)
	if err != nil || claimed == nil || claimed.ID != record.RunID {
		t.Fatalf("claim = %+v, %v", claimed, err)
	}
	artifact, err := f.db.Artifacts.CreateArtifact(ctx, run.Artifact{
		OwnerID: testOwner, SessionID: record.SessionID, TurnID: record.RunID,
		Path: "alerts.csv", Name: "alerts.csv", MediaType: "text/csv", SizeBytes: 4, Persisted: true,
	}, []byte("none"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Conversations.CompleteStep(ctx, record.RunID, "test-worker", run.Completion{
		Status: run.Succeeded, UpdatedAt: now, Output: "Alerts summarized",
	}); err != nil {
		t.Fatal(err)
	}
	f.service.Wait()
	history := f.runs(t, item.ID)
	if len(history) != 1 || history[0].Summary != "Alerts summarized" ||
		history[0].Status != "succeeded" || history[0].StartedAt == nil {
		t.Fatalf("completed isolated turn = %+v", history)
	}
	entries, err := notifications.ListNotifications(ctx, testOwner, false, 1)
	link := origin + "/api/v1/artifacts/" + artifact.ID + "/download"
	if err != nil || len(entries) != 1 || !strings.Contains(entries[0].Body, "alerts.csv (4 bytes)") ||
		!strings.Contains(entries[0].Body, link) {
		t.Fatalf("notification missing scheduled artifact: %+v, %v", entries, err)
	}
}

func TestRunCompletionAndNotification(t *testing.T) {
	for _, test := range []struct {
		name         string
		turn         run.Status
		wantStatus   string
		wantSummary  string
		wantError    string
		silenceEarly bool
	}{
		{name: "success", turn: run.Succeeded, wantStatus: "succeeded", wantSummary: "Report ready"},
		{name: "failure", turn: run.Failed, wantStatus: "failed", wantError: "Report ready"},
		{name: "stopped", turn: run.Stopped, wantStatus: "failed", wantError: "The scheduled turn was stopped"},
		{name: "silenced during submit", turn: run.Succeeded, wantStatus: "silenced", wantSummary: "No changes", silenceEarly: true},
		{name: "silenced during wait", turn: run.Failed, wantStatus: "silenced", wantSummary: "No changes"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			input := cronInput()
			input.NotifyMode, input.NotifyChannels = "on_error", []string{"team"}
			item := f.create(t, input)
			outcomes := make(chan ScheduleOutcome, 2)
			f.service.Notifier = notifierFunc(func(_ context.Context, outcome ScheduleOutcome) error {
				outcomes <- outcome
				return nil
			})
			if test.silenceEarly {
				f.runner.submit = func(ctx context.Context, owner, _, _ string, msg run.SystemMessage, _ run.Options) error {
					return f.service.MarkRunSilenced(ctx, owner, msg.ScheduleRunID, " No changes ")
				}
			}
			release := make(chan struct{})
			started := f.service.now()
			f.runner.wait = func(ctx context.Context, owner, session, id string) (run.Run, error) {
				if owner != testOwner || session != f.agent.SessionID || id == "" {
					t.Errorf("wait for unexpected turn %s %s %s", owner, session, id)
				}
				select {
				case <-release:
					return run.Run{ID: id, StartedAt: &started, Status: test.turn, Output: "Report ready"}, nil
				case <-ctx.Done():
					return run.Run{}, ctx.Err()
				}
			}
			request, cancel := context.WithCancel(t.Context())
			record, err := f.service.RunNow(request, testOwner, f.agent.ID, item.ID)
			cancel()
			if err != nil {
				t.Fatal(err)
			}
			if test.wantStatus == "silenced" && !test.silenceEarly {
				assertSilenced(t, f, record)
			}
			close(release)
			f.service.Wait()
			history := f.runs(t, item.ID)
			if len(history) != 1 || history[0].Status != test.wantStatus || history[0].Summary != test.wantSummary ||
				history[0].ErrorText != test.wantError || history[0].FinishedAt == nil || history[0].StartedAt == nil ||
				history[0].RunID != record.RunID {
				t.Fatalf("run history = %+v", history)
			}
			got := f.get(t, item.ID)
			if got.LastStatus != test.wantStatus || got.LastError != test.wantError || got.NextRunAt == nil {
				t.Errorf("schedule outcome = %+v", got)
			}
			assertNotification(t, outcomes, item, history[0])
			if err := f.service.MarkRunSilenced(t.Context(), testOwner, record.ID, "too late"); !errors.Is(err, pinagent.ErrNotFound) {
				t.Errorf("silence completed run error = %v", err)
			}
		})
	}
}

func assertSilenced(t *testing.T, f *testFixture, record pinagent.ScheduleRun) {
	t.Helper()
	if err := f.service.MarkRunSilenced(t.Context(), "other", record.ID, "cross-owner"); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatal(err)
	}
	if err := f.service.MarkRunSilenced(t.Context(), testOwner, record.ID, "No changes"); err != nil {
		t.Fatal(err)
	}
	if err := f.service.MarkRunSilenced(t.Context(), testOwner, record.ID, "New reason"); err != nil {
		t.Fatal(err)
	}
	history := f.runs(t, record.ScheduleID)
	if len(history) != 1 || history[0].Status != "silenced" || history[0].FinishedAt != nil || history[0].Summary != "No changes" {
		t.Fatalf("silenced active run = %+v", history)
	}
}

func assertNotification(t *testing.T, outcomes <-chan ScheduleOutcome, item pinagent.Schedule, record pinagent.ScheduleRun) {
	t.Helper()
	if len(outcomes) != 1 {
		t.Fatalf("got %d notifications, want one", len(outcomes))
	}
	got := <-outcomes
	if got.OwnerID != record.OwnerID || got.PinAgentID != record.PinAgentID || got.ScheduleID != item.ID ||
		got.ScheduleName != item.Name || got.ScheduleRunID != record.ID || got.SessionID != record.SessionID ||
		got.Status != record.Status || got.Summary != record.Summary || got.ErrorText != record.ErrorText ||
		got.NotifyMode != item.NotifyMode || !slices.Equal(got.NotifyChannels, item.NotifyChannels) {
		t.Fatalf("outcome = %+v", got)
	}
}

func TestSubmissionFailureIsRecorded(t *testing.T) {
	f := newFixture(t)
	item := f.create(t, cronInput())
	failure := errors.New("runner unavailable")
	f.runner.submit = func(context.Context, string, string, string, run.SystemMessage, run.Options) error {
		return failure
	}
	record, err := f.service.RunNow(t.Context(), testOwner, f.agent.ID, item.ID)
	if !errors.Is(err, failure) || record.Status != "failed" || record.ErrorText != failure.Error() || record.FinishedAt == nil {
		t.Fatalf("RunNow = %+v, %v", record, err)
	}
	saved := f.get(t, item.ID)
	if saved.LastStatus != "failed" || saved.LastError != failure.Error() {
		t.Fatalf("failure status = %+v", saved)
	}
}

func TestServeSweepsAndWaitsForWatchers(t *testing.T) {
	f := newFixture(t)
	item := f.create(t, cronInput())
	f.service.SweepInterval = 2 * time.Millisecond
	started := make(chan struct{})
	f.runner.wait = func(ctx context.Context, _, _, _ string) (run.Run, error) {
		close(started)
		<-ctx.Done()
		return run.Run{}, ctx.Err()
	}
	serveCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		f.service.Serve(serveCtx)
	}()
	f.now.Add(int64(time.Hour))
	select {
	case <-started:
	case <-serveCtx.Done():
		t.Fatal("Serve did not start a watcher")
	}
	cancel()
	<-stopped
	f.service.Wait()
	history := f.runs(t, item.ID)
	if len(history) != 1 || history[0].Status != "failed" || history[0].FinishedAt == nil {
		t.Fatalf("history after service shutdown = %+v", history)
	}
	if _, err := f.service.RunNow(t.Context(), testOwner, f.agent.ID, item.ID); !errors.Is(err, context.Canceled) {
		t.Errorf("new submission after Wait = %v", err)
	}
}

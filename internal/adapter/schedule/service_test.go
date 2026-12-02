package schedule

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

func TestScheduleCRUD(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	item := f.create(t, cronInput())
	assertTime(t, item.NextRunAt, "2026-06-01T13:00:00Z")
	if !item.Enabled || item.Timezone != "UTC" || item.SessionMode != "main" || item.OverlapPolicy != "skip" ||
		item.NotifyMode != "agent" || item.MaxRuns != 0 || item.ExpiresAt != nil {
		t.Fatalf("unexpected defaults: %+v", item)
	}
	if _, err := f.service.Get(ctx, "other", f.agent.ID, item.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-owner get error = %v", err)
	}
	if _, err := f.service.Update(ctx, testOwner, "other-agent", item.ID, UpdateInput{}); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-agent update error = %v", err)
	}
	items, err := f.service.List(ctx, testOwner, f.agent.ID)
	if err != nil || len(items) != 1 || items[0].ID != item.ID {
		t.Fatalf("list = %+v, %v", items, err)
	}
	updated, err := f.service.Update(ctx, testOwner, f.agent.ID, item.ID, UpdateInput{
		Name: new("  New name  "), CronExpr: new("30 9 * * *"), Timezone: new("America/New_York"),
		SessionMode: new("isolated"), NotifyChannels: new([]string{"team"}),
	})
	if err != nil || updated.Name != "New name" || updated.Prompt != item.Prompt || updated.SessionMode != "isolated" ||
		len(updated.NotifyChannels) != 1 || updated.NotifyChannels[0] != "team" {
		t.Fatalf("update = %+v, %v", updated, err)
	}
	assertTime(t, updated.NextRunAt, "2026-06-01T13:30:00Z")
	if err := f.service.Delete(ctx, testOwner, f.agent.ID, item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.ListRuns(ctx, testOwner, f.agent.ID, item.ID, 10); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("deleted schedule history error = %v", err)
	}
}

func TestScheduleValidatesInputs(t *testing.T) {
	f := newFixture(t)
	for _, test := range []struct {
		name string
		edit func(*CreateInput)
	}{
		{"blank name", func(i *CreateInput) { i.Name = "  " }},
		{"long name", func(i *CreateInput) { i.Name = strings.Repeat("世", 81) }},
		{"blank prompt", func(i *CreateInput) { i.Prompt = "  " }},
		{"long prompt", func(i *CreateInput) { i.Prompt = strings.Repeat("世", 4001) }},
		{"bad kind", func(i *CreateInput) { i.Kind = "repeating" }},
		{"missing cron", func(i *CreateInput) { i.CronExpr = "" }},
		{"bad cron", func(i *CreateInput) { i.CronExpr = "@never" }},
		{"impossible cron", func(i *CreateInput) { i.CronExpr = "0 0 31 2 *" }},
		{"cron with delay", func(i *CreateInput) { i.DelaySeconds = new(int64(60)) }},
		{"bad timezone", func(i *CreateInput) { i.Timezone = "Mars/Olympus" }},
		{"invalid session", func(i *CreateInput) { i.SessionMode = "shared" }},
		{"invalid overlap", func(i *CreateInput) { i.OverlapPolicy = "replace" }},
		{"invalid notify mode", func(i *CreateInput) { i.NotifyMode = "sometimes" }},
		{"negative timeout", func(i *CreateInput) { i.TimeoutSeconds = new(int64(-1)) }},
		{"timeout overflow", func(i *CreateInput) { i.TimeoutSeconds = new(int64(math.MaxInt64)) }},
		{"negative limit", func(i *CreateInput) { i.MaxRuns = new(int64(-1)) }},
		{"past expiration", func(i *CreateInput) { i.ExpiresAt = new(f.service.now().Add(-time.Hour)) }},
		{"missing one-shot time", func(i *CreateInput) { i.Kind, i.CronExpr = "once", "" }},
		{"zero delay", func(i *CreateInput) { i.Kind, i.CronExpr, i.DelaySeconds = "once", "", new(int64(0)) }},
		{"past one-shot time", func(i *CreateInput) { i.Kind, i.CronExpr, i.RunAt = "once", "", new(f.service.now()) }},
		{"ambiguous one-shot time", func(i *CreateInput) {
			i.Kind, i.CronExpr, i.DelaySeconds, i.RunAt = "once", "", new(int64(60)), new(f.service.now().Add(time.Hour))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := cronInput()
			test.edit(&input)
			if _, err := f.service.Create(t.Context(), testOwner, f.agent.ID, input); !errors.Is(err, pinagent.ErrInvalid) {
				t.Fatalf("create error = %v", err)
			}
		})
	}
	item := f.create(t, CreateInput{
		Name: strings.Repeat("世", 80), Prompt: strings.Repeat("世", 4000), Kind: "once", DelaySeconds: new(int64(45)),
	})
	assertTime(t, item.RunAt, "2026-06-01T12:05:45Z")
	assertTime(t, item.NextRunAt, "2026-06-01T12:05:45Z")
	if _, err := f.service.Update(t.Context(), testOwner, f.agent.ID, item.ID,
		UpdateInput{Timezone: new("Invalid/Zone")}); !errors.Is(err, pinagent.ErrInvalid) {
		t.Fatalf("update error = %v", err)
	}
}

func TestSchedulePauseAndResume(t *testing.T) {
	f := newFixture(t)
	item := f.create(t, cronInput())
	paused, err := f.service.SetEnabled(t.Context(), testOwner, f.agent.ID, item.ID, false)
	if err != nil || paused.Enabled || paused.NextRunAt != nil {
		t.Fatalf("pause = %+v, %v", paused, err)
	}
	f.now.Add(int64(3 * time.Hour))
	assertSwept(t, f.service, 0)
	resumed, err := f.service.SetEnabled(t.Context(), testOwner, f.agent.ID, item.ID, true)
	if err != nil || !resumed.Enabled {
		t.Fatalf("resume = %+v, %v", resumed, err)
	}
	assertTime(t, resumed.NextRunAt, "2026-06-01T16:00:00Z")
}

func TestScheduleLimits(t *testing.T) {
	f := newFixture(t)
	input := cronInput()
	input.MaxRuns = new(int64(1))
	limited := f.create(t, input)
	input.Name, input.MaxRuns, input.TimeoutSeconds = "Expiring", nil, new(int64(30*60))
	expiring := f.create(t, input)
	assertTime(t, expiring.ExpiresAt, "2026-06-01T12:35:00Z")
	f.now.Add(int64(time.Hour))
	assertSwept(t, f.service, 1)
	saved := f.get(t, limited.ID)
	if saved.RunCount != 1 || saved.NextRunAt != nil || saved.LastRunAt == nil {
		t.Fatalf("limited schedule = %+v", saved)
	}
	saved = f.get(t, expiring.ID)
	if saved.Enabled || saved.RunCount != 0 || saved.NextRunAt != nil || len(f.runs(t, expiring.ID)) != 0 {
		t.Fatalf("expired schedule = %+v", saved)
	}
	if _, err := f.service.SetEnabled(t.Context(), testOwner, f.agent.ID, expiring.ID, true); !errors.Is(err, pinagent.ErrInvalid) {
		t.Fatalf("resume expired error = %v", err)
	}
	f.now.Add(int64(time.Hour))
	assertSwept(t, f.service, 0)
	f.service.Wait()
}

func TestOneShotPauseResumeAndRearm(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	item := f.create(t, CreateInput{Name: "Reminder", Prompt: "Remind me", Kind: "once", DelaySeconds: new(int64(30))})
	if _, err := f.service.SetEnabled(ctx, testOwner, f.agent.ID, item.ID, false); err != nil {
		t.Fatal(err)
	}
	f.now.Add(int64(time.Minute))
	resumed, err := f.service.SetEnabled(ctx, testOwner, f.agent.ID, item.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	assertTime(t, resumed.NextRunAt, "2026-06-01T12:06:00Z")
	assertSwept(t, f.service, 1)
	assertSwept(t, f.service, 0)
	if _, err := f.service.SetEnabled(ctx, testOwner, f.agent.ID, item.ID, true); !errors.Is(err, pinagent.ErrInvalid) {
		t.Fatalf("resume consumed timer error = %v", err)
	}
	rearmed, err := f.service.Update(ctx, testOwner, f.agent.ID, item.ID, UpdateInput{DelaySeconds: new(int64(30))})
	if err != nil {
		t.Fatal(err)
	}
	assertTime(t, rearmed.NextRunAt, "2026-06-01T12:06:30Z")
	f.now.Add(int64(time.Minute))
	assertSwept(t, f.service, 1)
	f.service.Wait()
	if got := f.runs(t, item.ID); len(got) != 2 || got[0].Trigger != "scheduled" || got[1].Status != "succeeded" {
		t.Fatalf("one-shot history = %+v", got)
	}
}

type simultaneousClaims struct {
	pinagent.ScheduleStore
	ready   chan struct{}
	release chan struct{}
}

func (store simultaneousClaims) ClaimScheduleRun(ctx context.Context, owner, id string, expected time.Time,
	next *time.Time, now time.Time,
) (pinagent.Schedule, bool, error) {
	store.ready <- struct{}{}
	select {
	case <-store.release:
		return store.ScheduleStore.ClaimScheduleRun(ctx, owner, id, expected, next, now)
	case <-ctx.Done():
		return pinagent.Schedule{}, false, ctx.Err()
	}
}

func TestSweeperClaimsAcrossInstances(t *testing.T) {
	f := newFixture(t)
	item := f.create(t, cronInput())
	f.now.Add(int64(5 * time.Hour))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	store := simultaneousClaims{f.db.PinAgents, make(chan struct{}, 2), make(chan struct{})}
	services := []*Service{f.service, f.newService(f.service.Lifetime)}
	var sweeps sync.WaitGroup
	counts := make(chan int, len(services))
	for _, service := range services {
		service.Schedules = store
		sweeps.Go(func() {
			count, err := service.SweepOnce(ctx)
			if err != nil {
				t.Error(err)
			}
			counts <- count
			service.Wait()
		})
	}
	for range services {
		select {
		case <-store.ready:
		case <-ctx.Done():
			t.Fatal("both services did not attempt the same due occurrence")
		}
	}
	close(store.release)
	sweeps.Wait()
	close(counts)
	total := 0
	for count := range counts {
		total += count
	}
	saved := f.get(t, item.ID)
	if total != 1 || saved.RunCount != 1 || f.runner.submissions.Load() != 1 || len(f.runs(t, item.ID)) != 1 {
		t.Fatalf("claim winners = %d, schedule = %+v", total, saved)
	}
	assertTime(t, saved.NextRunAt, "2026-06-01T18:00:00Z")
}

func TestManualRunOnPausedSchedule(t *testing.T) {
	f := newFixture(t)
	input := cronInput()
	input.Enabled = new(false)
	item := f.create(t, input)
	f.setPlugins(t, nil)
	if _, err := f.service.RunNow(t.Context(), testOwner, f.agent.ID, item.ID); !errors.Is(err, pinagent.ErrDisabled) {
		t.Fatalf("disabled plugin RunNow error = %v", err)
	}
	f.setPlugins(t, []string{run.PluginSchedule})
	record, err := f.service.RunNow(t.Context(), testOwner, f.agent.ID, item.ID)
	if err != nil || record.Trigger != "manual" || record.Status != "queued" || record.RunID == "" || record.SessionID != "main" {
		t.Fatalf("RunNow = %+v, %v", record, err)
	}
	f.service.Wait()
	saved := f.get(t, item.ID)
	if saved.RunCount != 0 || saved.NextRunAt != nil || saved.Enabled || saved.LastStatus != "succeeded" {
		t.Fatalf("manual run changed recurrence or lost outcome: %+v", saved)
	}
}

func assertTime(t *testing.T, got *time.Time, want string) {
	t.Helper()
	if got == nil || !got.Equal(parseTime(t, want)) {
		t.Fatalf("time = %v, want %s", got, want)
	}
}

func assertSwept(t *testing.T, service *Service, want int) {
	t.Helper()
	if got, err := service.SweepOnce(t.Context()); err != nil || got != want {
		t.Fatalf("swept %d, want %d, error %v", got, want, err)
	}
}

func TestUpdateScheduleExpiration(t *testing.T) {
	f := newFixture(t)
	input := cronInput()
	input.ExpiresAt = new(f.service.now().Add(time.Hour))
	item := f.create(t, input)
	assertTime(t, item.ExpiresAt, "2026-06-01T13:05:00Z")
	renewed, err := f.service.Update(t.Context(), testOwner, f.agent.ID, item.ID, UpdateInput{TimeoutSeconds: new(int64(60))})
	if err != nil || renewed.NextRunAt != nil {
		t.Fatalf("renewed = %+v, %v", renewed, err)
	}
	assertTime(t, renewed.ExpiresAt, "2026-06-01T12:06:00Z")
	updated, err := f.service.Update(t.Context(), testOwner, f.agent.ID, item.ID, UpdateInput{TimeoutSeconds: new(int64(0))})
	if err != nil || updated.ExpiresAt != nil {
		t.Fatalf("cleared expiration = %+v, %v", updated, err)
	}
	assertTime(t, updated.NextRunAt, "2026-06-01T13:00:00Z")
}

func TestSweeperSkipsDisabledPlugin(t *testing.T) {
	f := newFixture(t)
	item := f.create(t, cronInput())
	f.setPlugins(t, nil)
	f.now.Add(int64(time.Hour))
	assertSwept(t, f.service, 1)
	history := f.runs(t, item.ID)
	if f.runner.submissions.Load() != 0 || len(history) != 1 || history[0].Status != "skipped" {
		t.Fatalf("disabled plugin history = %+v", history)
	}
	assertTime(t, f.get(t, item.ID).NextRunAt, "2026-06-01T14:00:00Z")
}

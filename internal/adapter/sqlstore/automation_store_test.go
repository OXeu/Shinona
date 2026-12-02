package sqlstore

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/pinagent"
)

func testSchedule(t *testing.T, store *PinAgentStore, draft pinagent.Schedule) pinagent.Schedule {
	t.Helper()
	draft.Name = "Nightly"
	created, err := store.CreateSchedule(t.Context(), draft)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func TestScheduleStoreClaimGuards(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	agent := createTestPin(t, db)
	store := db.PinAgents
	ctx := t.Context()
	now := time.Date(2026, 8, 24, 21, 0, 0, 987654321, time.FixedZone("local", 3600))
	previous := now.Add(-time.Hour)
	pending := now.Add(time.Hour)
	base := pinagent.Schedule{
		OwnerID: agent.OwnerID, PinAgentID: agent.ID, Kind: "cron", CronExpr: "0 * * * *",
		Timezone: "UTC", Prompt: "Run the report", SessionMode: "main", OverlapPolicy: "skip",
		Enabled: true, NextRunAt: &previous, NotifyMode: "on_error", NotifyChannels: []string{"team", "personal"},
	}
	for _, tc := range []struct {
		id      string
		enabled bool
		next    *time.Time
		expires *time.Time
		max     int64
		count   int64
	}{
		{id: "a-due", enabled: true, next: &previous, max: 1},
		{id: "b-due", enabled: true, next: &previous},
		{id: "disabled", next: &previous},
		{id: "future", enabled: true, next: &pending},
		{id: "expired", enabled: true, next: &previous, expires: &now},
		{id: "exhausted", enabled: true, next: &previous, max: 2, count: 2},
		{id: "unscheduled", enabled: true},
	} {
		draft := base
		draft.ID, draft.Enabled, draft.NextRunAt, draft.ExpiresAt = tc.id, tc.enabled, tc.next, tc.expires
		draft.MaxRuns, draft.RunCount = tc.max, tc.count
		testSchedule(t, store, draft)
		if tc.id != "a-due" && tc.id != "b-due" && tc.next != nil {
			next := pending.Add(time.Hour)
			_, claimed, err := store.ClaimScheduleRun(ctx, agent.OwnerID, tc.id, *tc.next, &next, now)
			if err != nil || claimed {
				t.Fatalf("claim %s = %t, %v", tc.id, claimed, err)
			}
		}
	}
	due, err := store.ListDueSchedules(ctx, now, 20)
	if err != nil || len(due) != 2 || due[0].ID != "a-due" || due[1].ID != "b-due" {
		t.Fatalf("due schedules = %+v, %v", due, err)
	}
	limited, err := store.ListDueSchedules(ctx, now, 1)
	if err != nil || len(limited) != 1 || limited[0].ID != "a-due" {
		t.Fatalf("limited due schedules = %+v, %v", limited, err)
	}
	for _, attempt := range []struct {
		ownerID  string
		expected time.Time
	}{{otherPinOwner, previous}, {agent.OwnerID, previous.Add(-time.Second)}} {
		_, claimed, err := store.ClaimScheduleRun(ctx, attempt.ownerID, "a-due", attempt.expected, &pending, now)
		if err != nil || claimed {
			t.Fatalf("unmatched claim = %t, %v", claimed, err)
		}
	}
	got, claimed, err := store.ClaimScheduleRun(ctx, agent.OwnerID, "a-due", previous, &pending, now)
	if err != nil || !claimed || got.RunCount != 1 || got.NextRunAt == nil || got.LastRunAt == nil {
		t.Fatalf("claim = %+v, %t, %v", got, claimed, err)
	}
	if !got.LastRunAt.Equal(store.automationTime(now)) || !got.NextRunAt.Equal(store.automationTime(pending)) {
		t.Errorf("stored claim timestamps = (%v, %v)", got.LastRunAt, got.NextRunAt)
	}
	if _, claimed, err := store.ClaimScheduleRun(ctx, agent.OwnerID, got.ID, pending, nil, pending); err != nil || claimed {
		t.Errorf("claim beyond max runs = %t, %v", claimed, err)
	}
	b := due[1]
	got, claimed, err = store.ClaimScheduleRun(ctx, agent.OwnerID, b.ID, *b.NextRunAt, nil, now)
	if err != nil || !claimed || got.RunCount != 1 || got.NextRunAt != nil {
		t.Fatalf("final occurrence claim = %+v, %t, %v", got, claimed, err)
	}
	if _, claimed, err := store.ClaimScheduleRun(ctx, agent.OwnerID, b.ID, previous, nil, now); err != nil || claimed {
		t.Errorf("repeated final occurrence claim = %t, %v", claimed, err)
	}
}

func TestScheduleStoreConcurrentClaim(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	agent := createTestPin(t, db)
	store := db.PinAgents
	previous := time.Now().UTC().Add(-time.Minute)
	now := previous.Add(time.Minute)
	next := now.Add(time.Hour)
	schedule := testSchedule(t, store, pinagent.Schedule{
		ID: "concurrent", OwnerID: agent.OwnerID, PinAgentID: agent.ID, Enabled: true, NextRunAt: &previous,
	})
	if _, claimed, err := store.ClaimScheduleRun(t.Context(), agent.OwnerID, schedule.ID, previous, &previous, now); claimed ||
		!errors.Is(err, pinagent.ErrInvalid) {
		t.Fatalf("non-advancing claim = %t, %v", claimed, err)
	}
	var wg sync.WaitGroup
	type attempt struct {
		claimed bool
		err     error
	}
	const callers = 8
	results := make(chan attempt, callers)
	start := make(chan struct{})
	for range callers {
		wg.Go(func() {
			<-start
			_, claimed, err := store.ClaimScheduleRun(t.Context(), agent.OwnerID, schedule.ID, previous, &next, now)
			results <- attempt{claimed, err}
		})
	}
	close(start)
	wg.Wait()
	close(results)
	winners := 0
	for result := range results {
		if result.err != nil {
			t.Error(result.err)
		}
		if result.claimed {
			winners++
		}
	}
	stored, err := store.GetSchedule(t.Context(), agent.OwnerID, schedule.ID)
	if err != nil || winners != 1 || stored.RunCount != 1 {
		t.Fatalf("claim winners = %d, stored count = %d, %v", winners, stored.RunCount, err)
	}
}

func TestScheduleStoreCRUDAndSweep(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	agent := createTestPin(t, db)
	store := db.PinAgents
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	old := now.Add(-time.Hour)
	const cron = "0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29," +
		"30,31,32,33,34,35,36,37,38,39,40,41,42,43,44,45,46,47,48,49,50,51,52,53,54,55,56,57,58 " +
		"0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22 * * *"
	draft := pinagent.Schedule{
		ID: "nightly", OwnerID: agent.OwnerID, PinAgentID: agent.ID, Enabled: true, RunCount: 1, CronExpr: cron,
		NextRunAt: &old, LastRunAt: &old, ExpiresAt: &now, NotifyChannels: []string{"team", "personal"},
	}
	created := testSchedule(t, store, draft)
	if stored, err := store.GetSchedule(ctx, created.OwnerID, created.ID); err != nil ||
		!slices.Equal(stored.NotifyChannels, draft.NotifyChannels) || !stored.CreatedAt.Equal(created.CreatedAt) ||
		stored.CronExpr != cron {
		t.Fatalf("stored schedule = %+v, %v", stored, err)
	}
	if _, err := store.GetSchedule(ctx, otherPinOwner, created.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-owner get = %v", err)
	}
	if err := store.DeleteSchedule(ctx, otherPinOwner, created.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-owner delete = %v", err)
	}
	if got, err := store.ListSchedules(ctx, otherPinOwner, agent.ID); err != nil || len(got) != 0 {
		t.Fatalf("cross-owner schedules = %+v, %v", got, err)
	}
	created.NotifyChannels = []string{"updated"}
	created.LastStatus, created.LastError = "failed", "timeout"
	created.RunCount, created.LastRunAt = 0, nil
	updated, err := store.UpdateSchedule(ctx, created)
	if err != nil || !slices.Equal(updated.NotifyChannels, created.NotifyChannels) || updated.LastStatus != "failed" ||
		updated.LastError != "timeout" || updated.RunCount != 1 || updated.LastRunAt == nil || !updated.LastRunAt.Equal(old) {
		t.Fatalf("updated schedule = %+v, %v", updated, err)
	}
	draft.ID = "earlier"
	draft.ExpiresAt = &old
	testSchedule(t, store, draft)
	expired, err := store.SweepExpiredSchedules(ctx, now, 1)
	if err != nil || len(expired) != 1 || expired[0].ID != "earlier" || expired[0].Enabled || expired[0].NextRunAt != nil {
		t.Fatalf("first sweep = %+v, %v", expired, err)
	}
	expired, err = store.SweepExpiredSchedules(ctx, now, 1)
	if err != nil || len(expired) != 1 || expired[0].ID != created.ID || expired[0].RunCount != 1 {
		t.Fatalf("second sweep = %+v, %v", expired, err)
	}
	listed, err := store.ListSchedules(ctx, agent.OwnerID, agent.ID)
	if err != nil || len(listed) != 2 || listed[0].Enabled || listed[1].Enabled {
		t.Fatalf("swept schedules = %+v, %v", listed, err)
	}
	if err := store.DeleteSchedule(ctx, agent.OwnerID, created.ID); err != nil {
		t.Fatal(err)
	}
}

func TestScheduleRunsAndNotificationCascade(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	agent := createTestPin(t, db)
	store := db.PinAgents
	ctx := t.Context()
	schedule := testSchedule(t, store, pinagent.Schedule{ID: "scheduled", OwnerID: agent.OwnerID, PinAgentID: agent.ID})
	item := pinagent.ScheduleRun{
		ID: "schedule-run", OwnerID: otherPinOwner, PinAgentID: agent.ID,
		ScheduleID: schedule.ID, Trigger: "scheduled", Status: "queued",
	}
	if _, err := store.CreateScheduleRun(ctx, item); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-owner schedule run = %v", err)
	}
	item.OwnerID = agent.OwnerID
	item, err := store.CreateScheduleRun(ctx, item)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateScheduleRun(ctx, pinagent.ScheduleRun{
		ID: item.ID, OwnerID: otherPinOwner,
	}); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-owner schedule run update = %v", err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	item.StartedAt, item.FinishedAt = &now, new(now.Add(time.Second))
	item.SessionID, item.RunID, item.Status, item.Summary = agent.SessionID, "turn", "succeeded", "Report ready"
	updated, err := store.UpdateScheduleRun(ctx, item)
	if err != nil || updated.Status != item.Status || updated.FinishedAt == nil || !updated.FinishedAt.Equal(*item.FinishedAt) {
		t.Fatalf("updated schedule run = %+v, %v", updated, err)
	}
	runs, err := store.ListScheduleRuns(ctx, agent.OwnerID, schedule.ID, 1)
	if err != nil || len(runs) != 1 || runs[0].Summary != item.Summary || runs[0].RunID != item.RunID {
		t.Fatalf("schedule runs = %+v, %v", runs, err)
	}
	notice := pinagent.Notification{
		ID: "report", OwnerID: otherPinOwner, PinAgentID: agent.ID, SessionID: agent.SessionID,
		ScheduleID: schedule.ID, ScheduleRunID: item.ID, Source: "schedule", Severity: "info", Title: "Report ready",
	}
	if _, err := store.CreateNotification(ctx, notice); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-owner linked notification = %v", err)
	}
	notice.OwnerID = agent.OwnerID
	if _, err := store.CreateNotification(ctx, notice); err != nil {
		t.Fatal(err)
	}
	if err := store.DeletePinAgent(ctx, agent.OwnerID, agent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetSchedule(ctx, agent.OwnerID, schedule.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("schedule after agent deletion = %v", err)
	}
	runs, err = store.ListScheduleRuns(ctx, agent.OwnerID, schedule.ID, 0)
	if err != nil || len(runs) != 0 {
		t.Errorf("schedule runs after agent deletion = %+v, %v", runs, err)
	}
	if notices, err := store.ListNotifications(ctx, agent.OwnerID, false, 0); err != nil || len(notices) != 0 {
		t.Errorf("notifications after agent deletion = %+v, %v", notices, err)
	}
}

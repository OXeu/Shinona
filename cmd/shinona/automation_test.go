package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/adapter/pigo"
	"github.com/OXeu/shinona/internal/adapter/schedule"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

func TestScheduleNotificationWiring(t *testing.T) {
	app, db, _ := settingsTestApp(t, nil)
	ctx := t.Context()
	service := run.NewService(db.RunStores(), app.ResolveForAccount, newUUIDString, &run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
	pins := app.pinAgentServices(ctx, db.PinAgents, service, slog.New(slog.DiscardHandler))
	pins.Schedules.Runner = automationTurnRunner{tools: app.plugins, service: service}
	t.Cleanup(pins.Schedules.Wait)
	agent, _, err := pins.Agents.Create(ctx, "alice", pinagent.AgentDraft{
		Name: new("Reports"), EnabledPlugins: new([]string{run.PluginSchedule, run.PluginNotify}),
	})
	if err != nil {
		t.Fatal(err)
	}

	var runs []pinagent.ScheduleRun
	for _, name := range []string{"Report", "Quiet check"} {
		item, err := pins.Schedules.Create(ctx, agent.OwnerID, agent.ID, schedule.CreateInput{
			Name: name, Prompt: name, Kind: "once", DelaySeconds: new(int64(3600)), SessionMode: "isolated", NotifyMode: "always",
		})
		if err != nil {
			t.Fatal(err)
		}
		record, err := pins.Schedules.RunNow(ctx, agent.OwnerID, agent.ID, item.ID)
		if err != nil {
			t.Fatalf("run %s: %v", name, err)
		}
		runs = append(runs, record)
	}
	pins.Schedules.Wait()

	notifications, err := pins.Notifications.ListNotifications(ctx, agent.OwnerID, false, 50)
	if err != nil || len(notifications) != len(runs) {
		t.Fatalf("schedule notifications = %+v, %v", notifications, err)
	}
	report := "Report ready\n\nArtifacts\n- report.csv (4 bytes)\n  " +
		app.origin.String() + "/api/v1/artifacts/" + scheduledReportArtifactID + "/download"
	for i, want := range []struct{ status, source, body string }{
		{"succeeded", "schedule", report},
		{"silenced", "agent", "No anomalies"},
	} {
		record := runs[i]
		history, err := pins.Schedules.ListRuns(ctx, agent.OwnerID, agent.ID, record.ScheduleID, 1)
		if err != nil || len(history) != 1 || history[0].Status != want.status || history[0].FinishedAt == nil {
			t.Fatalf("history for %s = %+v, %v", record.ScheduleID, history, err)
		}
		if record.SessionID == agent.SessionID || !slices.ContainsFunc(notifications, func(notice pinagent.Notification) bool {
			return notice.ScheduleRunID == record.ID && notice.ScheduleID == record.ScheduleID &&
				notice.PinAgentID == agent.ID && notice.SessionID == record.SessionID && notice.Source == want.source &&
				notice.Body == want.body && notice.Silenced == (want.status == "silenced")
		}) {
			t.Fatalf("notification for run %+v did not match: %+v", record, notifications)
		}
	}
}

type automationTurnRunner struct {
	tools   pigo.PluginToolSource
	service *run.Service
}

const scheduledReportArtifactID = "scheduled-report"

func (r automationTurnRunner) CreateSession(ctx context.Context, owner, project string) (run.Session, error) {
	return r.service.CreateSession(ctx, owner, project)
}

func (r automationTurnRunner) SubmitSystem(
	ctx context.Context, owner, session, prompt string, system run.SystemMessage, options run.Options,
) (run.Run, error) {
	tools, _, _, err := r.tools.OpenPluginTools(ctx, run.Input{
		OwnerID: owner, SessionID: session, Payload: run.Payload{System: &system, Options: options},
	})
	if err != nil {
		return run.Run{}, err
	}
	if len(tools) != 2 || tools[0].Name != "schedule" || tools[1].Name != "notify" {
		return run.Run{}, fmt.Errorf("unexpected isolated turn tools: %v", tools)
	}
	turn := run.Run{ID: newUUIDString(), Status: run.Succeeded, Output: "Report ready"}
	if prompt == "Quiet check" {
		_, err := tools[1].Execute(ctx, map[string]any{"action": "silence", "reason": "No anomalies"})
		return turn, err
	}
	_, err = r.service.CreateArtifact(ctx, run.Artifact{
		ID: scheduledReportArtifactID, OwnerID: owner, SessionID: session, TurnID: turn.ID,
		Path: "report.csv", Name: "report.csv", MediaType: "text/csv", SizeBytes: 4, Persisted: true,
	}, []byte("a,b\n"))
	return turn, err
}

func (r automationTurnRunner) WaitRun(context.Context, string, string, string) (run.Run, error) {
	return run.Run{}, errors.New("test submitted a completed turn")
}

func TestServeSweepsSchedulesAndShutsDown(t *testing.T) {
	app, db, _ := settingsTestApp(t, nil)
	t.Setenv("SHINONA_DATABASE", dbtest.DSN(t))
	t.Setenv("SHINONA_ADDR", "127.0.0.1:0")
	logger := slog.New(slog.DiscardHandler)
	pins := app.pinAgentServices(t.Context(), db.PinAgents, nil, logger)
	agent, _, err := pins.Agents.Create(t.Context(), "alice", pinagent.AgentDraft{Name: new("Paused agent plugin")})
	if err != nil {
		t.Fatal(err)
	}
	// A persisted occurrence is already due when the server starts.
	pins.Schedules.Now = func() time.Time { return time.Now().Add(-time.Hour) }
	item, err := pins.Schedules.Create(t.Context(), agent.OwnerID, agent.ID, schedule.CreateInput{
		Name: "Due check", Prompt: "Check status", Kind: "once", DelaySeconds: new(int64(60)),
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	stopped := make(chan struct{})
	var serveErr error
	go func() {
		defer close(stopped)
		serveErr = serve(ctx, logger, nil)
	}()
	defer func() {
		cancel()
		select {
		case <-stopped:
			if serveErr != nil {
				t.Errorf("serve: %v", serveErr)
			}
		case <-time.After(5 * time.Second):
			t.Error("server did not stop after cancellation")
		}
	}()

	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			runs, err := pins.Schedules.ListRuns(ctx, agent.OwnerID, agent.ID, item.ID, 1)
			if err != nil {
				t.Fatal(err)
			}
			if len(runs) > 0 && runs[0].FinishedAt != nil {
				if runs[0].Trigger != "scheduled" || runs[0].Status != "skipped" {
					t.Fatalf("swept run = %+v", runs[0])
				}
				return
			}
		case <-stopped:
			t.Fatal("server stopped before sweeping the due schedule")
		case <-ctx.Done():
			t.Fatal("startup sweep did not complete the due schedule")
		}
	}
}

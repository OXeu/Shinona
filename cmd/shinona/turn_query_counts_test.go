package main

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/OXeu/shinona/internal/adapter/rest"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/settings"
	"github.com/OXeu/shinona/internal/timing"
)

type countedAdmissionMCP struct {
	settings.MCPRepository
	loads int
}

func (r *countedAdmissionMCP) MCPConfig(ctx context.Context, owner string) (settings.MCPConfig, error) {
	r.loads++
	return r.MCPRepository.MCPConfig(ctx, owner)
}

type admissionDispatcher func(context.Context, run.StepEvent) error

func (dispatch admissionDispatcher) DispatchStep(ctx context.Context, event run.StepEvent) error {
	return dispatch(ctx, event)
}

type admissionStepStore struct{ run.StepStore }

func (admissionStepStore) ListEligibleRuns(context.Context, time.Time, int) ([]run.Run, error) {
	return nil, nil
}

func TestTurnAdmissionQueryCounts(t *testing.T) {
	app, repo, _ := settingsTestApp(t, settings.Values{settings.E2BAPIKey: "fixture-key"})
	ctx := auth.WithUser(t.Context(), auth.User{ID: "alice"})
	mcp := &countedAdmissionMCP{MCPRepository: repo.Settings}
	app.mcpRuntime.repo = mcp
	stores := repo.RunStores()
	stores.Steps = admissionStepStore{StepStore: stores.Steps}
	var dispatched atomic.Int32
	stores.Dispatcher = admissionDispatcher(func(context.Context, run.StepEvent) error {
		dispatched.Add(1)
		return nil
	})
	service := run.NewService(
		stores, app.ResolveForAccount, uuid.NewString, &run.Controls{}, app.ProjectTargets, run.DefaultWorkspaceTimeouts(),
	)
	t.Cleanup(service.CloseStepSweeps)
	service.SetAdmissionTargetResolver(app.ResolveForAdmission)
	api := gin.New()
	rest.Register(api.Group(rest.Prefix), service, app.restSettings(), slog.New(slog.DiscardHandler), rest.DefaultConfig())
	session, err := service.CreateSession(ctx, "alice", "")
	if err != nil {
		t.Fatal(err)
	}
	path := "/sessions/" + session.ID + "/turns"
	post := func(path string, body any, status int, code string) *timing.Recorder {
		t.Helper()
		request, phases := timing.WithRecorder(ctx)
		response := performREST(t, api, request, http.MethodPost, path, body)
		if response.Code != status || (code != "" && !strings.Contains(response.Body.String(), code)) {
			t.Fatalf("POST %s returned %d: %s", path, response.Code, response.Body)
		}
		return phases
	}
	body := map[string]string{"prompt": "Review the workspace"}
	post(path, body, http.StatusBadRequest, "MISSING_MODEL_CONFIG")
	post("/sessions/missing/turns", body, http.StatusNotFound, "SESSION_NOT_FOUND")
	if dispatched.Load() != 0 {
		t.Fatal("rejected admission dispatched a step")
	}
	if err := repo.Settings.SaveModelSettings(ctx, "alice", settings.Values{
		settings.ModelBaseURL: "https://models.example.test/v1", settings.ModelID: "fixture", settings.ModelAPIKey: "model-key",
	}); err != nil {
		t.Fatal(err)
	}
	phases := post(path, body, http.StatusAccepted, "")
	assertTurnQueryBudget(t, phases, 5)
	if dispatched.Load() != 1 {
		t.Fatalf("dispatch completion count at HTTP return = %d, want 1", dispatched.Load())
	}
	post(path, body, http.StatusConflict, "ACTIVE_TURN")

	item, err := repo.Conversations.ClaimStep(ctx, "", "worker", time.Now().UTC(), time.Minute)
	if err != nil || item == nil {
		t.Fatalf("claim submitted turn: %+v, %v", item, err)
	}
	if err := repo.Conversations.CompleteStep(ctx, item.ID, "worker", run.Completion{
		Status: run.Failed, UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	post(path+"/"+item.ID+"/retry", map[string]string{"model": "other"}, http.StatusAccepted, "")
	if mcp.loads != 0 || dispatched.Load() != 2 {
		t.Errorf("submission and retry loaded MCP %d times and dispatched %d steps, want 0 and 2", mcp.loads, dispatched.Load())
	}
}

func assertTurnQueryBudget(t *testing.T, recorder *timing.Recorder, budget int) {
	t.Helper()
	metrics := recorder.Metrics()
	var queries, enqueue int
	for _, metric := range metrics {
		switch metric.Name {
		case "sqlite", "mysql", "postgres":
			queries += metric.Calls
		case "sqlite_enqueue", "mysql_enqueue", "postgres_enqueue":
			enqueue += metric.Calls
		}
	}
	if queries == 0 || queries > budget || enqueue != 1 {
		t.Errorf("turn submission recorded %d queries and %d enqueue phases, want 1–%d queries and one enqueue: %+v",
			queries, enqueue, budget, metrics)
	}
}

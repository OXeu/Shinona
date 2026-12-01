package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/OXeu/shinona/internal/adapter/rest"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/settings"
)

func TestProjectSandboxChangesRejectStaleSelections(t *testing.T) {
	var deleted atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /sandboxes/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"sandboxID": r.PathValue("id"), "state": "running"})
	})
	mux.HandleFunc("DELETE /sandboxes/{id}", func(w http.ResponseWriter, _ *http.Request) {
		deleted.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /sandboxes", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a stale request provisioned a sandbox")
		w.WriteHeader(http.StatusBadRequest)
	})
	remote := httptest.NewServer(mux)
	t.Cleanup(remote.Close)
	_, db, query := settingsTestApp(t, settings.Values{settings.E2BAPIKey: "fixture", settings.E2BBaseURL: remote.URL})
	query = peekSettingsQuery(t, query)
	const owner, path = "alice", "/projects/default/sandbox"
	if err := db.Projects.SaveProjectSandboxConfig(t.Context(), owner, "",
		run.ProjectSandboxConfig{Provider: sandbox.ProviderE2B}); err != nil {
		t.Fatal(err)
	}
	save := func(prior, id string) {
		t.Helper()
		if saved, err := db.E2B.SaveE2BSandbox(t.Context(), owner, "", remote.URL, prior, id, []byte(`{}`)); err != nil || !saved {
			t.Fatalf("save E2B binding: %t, %v", saved, err)
		}
	}
	save("", "old-sandbox")
	var selection struct {
		SandboxID string
		Effective struct{ Provider string }
	}
	body := query(owner, http.MethodGet, path, nil)
	if json.Unmarshal([]byte(body), &selection) != nil || selection.SandboxID != "old-sandbox" {
		t.Fatalf("load the original sandbox: %s", body)
	}
	save("old-sandbox", "replacement")
	selector := url.Values{"sandboxId": {selection.SandboxID}, "provider": {selection.Effective.Provider}}
	for _, operation := range []struct{ method, path string }{
		{http.MethodDelete, path}, {http.MethodPost, path + "/recreate"},
	} {
		if body := query(owner, operation.method, operation.path+"?"+selector.Encode(), nil); !strings.Contains(body, "PROJECT_SANDBOX_CHANGED") {
			t.Errorf("%s %s with an old sandbox ID: %s", operation.method, operation.path, body)
		}
	}
	saveTemplate := func(sandboxID string) string {
		t.Helper()
		return query(owner, http.MethodPut, path+"/config", map[string]any{
			"input":    map[string]any{"provider": sandbox.ProviderE2B, "template": "new-template"},
			"expected": map[string]any{"config": map[string]any{"provider": sandbox.ProviderE2B}, "sandboxId": sandboxID},
		})
	}
	for _, sandboxID := range []string{selection.SandboxID, ""} {
		body := saveTemplate(sandboxID)
		if !strings.Contains(body, "PROJECT_SANDBOX_CHANGED") {
			t.Errorf("change template with a stale sandbox ID %q: %s", sandboxID, body)
		}
	}
	if body := query(owner, http.MethodPut, path+"/config", map[string]any{
		"input":    map[string]any{"provider": sandbox.ProviderE2B, "timeoutSeconds": 60},
		"expected": map[string]any{"config": map[string]any{"provider": sandbox.ProviderE2B, "timeoutSeconds": 30}, "sandboxId": "replacement"},
	}); !strings.Contains(body, "PROJECT_SANDBOX_CHANGED") {
		t.Errorf("change timeout with a stale project config: %s", body)
	}
	selector.Set("sandboxId", "replacement")
	selector.Set("provider", sandbox.ProviderSSH)
	if body := query(owner, http.MethodDelete, path+"?"+selector.Encode(), nil); !strings.Contains(body, "PROJECT_SANDBOX_CHANGED") {
		t.Errorf("delete with a stale provider: %s", body)
	}
	if deleted.Load() != 0 {
		t.Fatalf("stale selections reached the E2B delete endpoint %d times", deleted.Load())
	}
	selector.Set("provider", sandbox.ProviderE2B)
	if body := query(owner, http.MethodDelete, path+"?"+selector.Encode(), nil); body != "" || deleted.Load() != 1 {
		t.Fatalf("delete a confirmed sandbox: %s (remote deletes: %d)", body, deleted.Load())
	}
	save("", "confirmed-sandbox")
	if body := saveTemplate("confirmed-sandbox"); body != "" || deleted.Load() != 2 {
		t.Fatalf("replace a confirmed sandbox: %s (remote deletes: %d)", body, deleted.Load())
	}
	config, err := db.Projects.ProjectSandboxConfig(t.Context(), owner, "")
	if err != nil || config == nil || config.Template != "new-template" {
		t.Fatalf("confirmed template change was not saved: %+v, %v", config, err)
	}
}

func TestRemovingProjectPreservesSandboxOnPreviousE2BControlPlane(t *testing.T) {
	var destroyed atomic.Bool
	previous := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/sandboxes/original-box" {
			t.Errorf("unexpected E2B request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		destroyed.Store(true)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(previous.Close)
	app, db, query := settingsTestApp(t, settings.Values{
		settings.E2BAPIKey: "fixture", settings.E2BBaseURL: "https://current.example.test",
	})
	ctx := t.Context()
	project := run.Project{ID: "fixture-project", OwnerID: "alice", Name: "Fixture"}
	if err := db.Projects.CreateProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	if err := db.Projects.SaveProjectSandboxConfig(ctx, project.OwnerID, project.ID,
		run.ProjectSandboxConfig{Provider: sandbox.ProviderE2B}); err != nil {
		t.Fatal(err)
	}
	saved, err := db.E2B.SaveE2BSandbox(ctx, project.OwnerID, project.ID, previous.URL, "", "original-box", []byte("{}"))
	if err != nil || !saved {
		t.Fatalf("save original E2B binding: %t, %v", saved, err)
	}
	query = peekSettingsQuery(t, query)
	path := "/projects/" + project.ID
	if response := query(project.OwnerID, http.MethodDelete, path, nil); !strings.Contains(response, "PROJECT_SANDBOX_CLEANUP_REQUIRED") {
		t.Fatalf("delete project with an unreachable original control plane: %s", response)
	}
	if _, err := db.Projects.Project(ctx, project.OwnerID, project.ID); err != nil {
		t.Fatalf("project was lost when cleanup could not finish: %v", err)
	}
	id, _, err := db.E2B.E2BSandbox(ctx, project.OwnerID, project.ID, previous.URL)
	if err != nil || id != "original-box" || destroyed.Load() {
		t.Fatalf("original E2B workspace was not retained for retry: %q, %v", id, err)
	}
	if _, err := app.Update(ctx, []settings.Change{{Key: settings.E2BBaseURL, Value: new(previous.URL)}}); err != nil {
		t.Fatal(err)
	}
	if response := query(project.OwnerID, http.MethodDelete, path, nil); response != "" || !destroyed.Load() {
		t.Fatalf("retry did not delete the project and its workspace: %s", response)
	}
	if _, err := db.Projects.Project(ctx, project.OwnerID, project.ID); !errors.Is(err, run.ErrProject) {
		t.Fatalf("deleted project still exists: %v", err)
	}
}

func TestProjectSandboxTimeoutOverridesReachProvisioning(t *testing.T) {
	type creation struct {
		TemplateID string
		Timeout    int
		AutoPause  bool
	}
	requests := make(chan creation, 4)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /sandboxes", func(w http.ResponseWriter, r *http.Request) {
		var request creation
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case requests <- request:
		default:
			t.Error("E2B received unexpected extra create requests")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"sandboxID":"fixture-box","envdVersion":"0.11.0","envdAccessToken":"token"}`)
	})
	mux.HandleFunc("DELETE /sandboxes/fixture-box", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	remote := httptest.NewServer(mux)
	t.Cleanup(remote.Close)
	app, db, _ := settingsTestApp(t, settings.Values{
		settings.E2BAPIKey: "fixture", settings.E2BBaseURL: remote.URL, settings.E2BProxyURL: remote.URL,
		settings.E2BAPIVersion: "v1", settings.E2BWorkDirectory: "/workspace",
		settings.E2BTemplate: "instance-template", settings.E2BTimeout: "480", settings.E2BOnTimeout: sandbox.TimeoutPause,
	})
	controls := &run.Controls{}
	service := run.NewService(
		db.RunStores(), app.ResolveForAccount, uuid.NewString, controls, app.ProjectTargets, run.DefaultWorkspaceTimeouts(),
	)
	api := gin.New()
	rest.Register(api.Group(rest.Prefix), service, app.restSettings(), slog.New(slog.DiscardHandler), rest.DefaultConfig())
	const owner = "alice"
	ctx := auth.WithUser(t.Context(), auth.User{ID: owner})
	for _, tt := range []struct {
		name   string
		input  map[string]any
		create creation
	}{
		{name: "duration override", input: map[string]any{"template": "project-template", "timeoutSeconds": 90},
			create: creation{TemplateID: "project-template", Timeout: 90, AutoPause: true}},
		{name: "action override", input: map[string]any{"onTimeout": sandbox.TimeoutKill},
			create: creation{TemplateID: "instance-template", Timeout: 480}},
		{name: "global fallback", create: creation{TemplateID: "instance-template", Timeout: 480, AutoPause: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			project, err := service.CreateProject(ctx, owner, tt.name)
			if err != nil {
				t.Fatal(err)
			}
			path := "/projects/" + project.ID + "/sandbox"
			if tt.input != nil {
				tt.input["provider"] = sandbox.ProviderE2B
				response := performSandboxREST(t, api, ctx, http.MethodPut, path+"/config", map[string]any{"input": tt.input})
				if response.Code != http.StatusNoContent {
					t.Fatalf("save project sandbox config: %d %s", response.Code, response.Body)
				}
			}
			checkCreate := func(path string) {
				t.Helper()
				response := performSandboxREST(t, api, ctx, http.MethodPost, path, nil)
				if response.Code != http.StatusNoContent {
					t.Fatalf("provision project sandbox: %d %s", response.Code, response.Body)
				}
				select {
				case request := <-requests:
					if request != tt.create {
						t.Fatalf("E2B received %+v, want %+v", request, tt.create)
					}
				default:
					t.Fatal("E2B did not receive a create request")
				}
			}
			checkCreate(path)
			if tt.input != nil {
				checkCreate(path + "/recreate")
			}
		})
	}
}

func TestChangingE2BDurationKeepsTheProjectSandbox(t *testing.T) {
	type call struct {
		path    string
		timeout int
	}
	calls := make(chan call, 16)
	const box = `{"sandboxID":"fixture-box","envdVersion":"0.11.0","envdAccessToken":"token"}`
	mux := http.NewServeMux()
	record := func(w http.ResponseWriter, r *http.Request, response int) {
		var request struct{ Timeout int }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode E2B request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case calls <- call{r.URL.Path, request.Timeout}:
		default:
			t.Error("unexpected extra E2B request")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(response)
		if response != http.StatusNoContent {
			_, _ = io.WriteString(w, box)
		}
	}
	mux.HandleFunc("POST /sandboxes", func(w http.ResponseWriter, r *http.Request) {
		record(w, r, http.StatusCreated)
	})
	mux.HandleFunc("POST /sandboxes/fixture-box/connect", func(w http.ResponseWriter, r *http.Request) {
		record(w, r, http.StatusOK)
	})
	mux.HandleFunc("POST /sandboxes/fixture-box/timeout", func(w http.ResponseWriter, r *http.Request) {
		record(w, r, http.StatusNoContent)
	})
	mux.HandleFunc("GET /sandboxes/fixture-box", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"sandboxID":"fixture-box","state":"running","lifecycle":{"onTimeout":"pause","autoResume":false}}`)
	})
	mux.HandleFunc("DELETE /sandboxes/fixture-box", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("changing the duration destroyed the active sandbox")
		w.WriteHeader(http.StatusNoContent)
	})
	remote := httptest.NewServer(mux)
	t.Cleanup(remote.Close)
	app, db, _ := settingsTestApp(t, settings.Values{
		settings.E2BAPIKey: "fixture", settings.E2BBaseURL: remote.URL, settings.E2BProxyURL: remote.URL,
		settings.E2BAPIVersion: "v1", settings.E2BWorkDirectory: "/workspace", settings.E2BTimeout: "480",
	})
	service := run.NewService(
		db.RunStores(), app.ResolveForAccount, uuid.NewString, &run.Controls{}, app.ProjectTargets, run.DefaultWorkspaceTimeouts(),
	)
	const owner = "alice"
	ctx := t.Context()
	if err := service.CreateProjectSandbox(ctx, owner, ""); err != nil {
		t.Fatal(err)
	}
	session, err := service.CreateSession(ctx, owner, "")
	if err != nil {
		t.Fatal(err)
	}
	open := func() {
		t.Helper()
		if err := service.WithWorkspace(ctx, owner, session.ID, func(context.Context, sandbox.Workspace) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	sandboxConfig := run.ProjectSandboxConfig{Provider: sandbox.ProviderE2B, TimeoutSeconds: 90}
	if err := service.SaveProjectSandbox(ctx, owner, "", sandboxConfig, "", nil); err != nil {
		t.Fatal(err)
	}
	open()
	open()
	if _, err := app.Update(ctx, []settings.Change{{Key: settings.E2BTimeout, Value: new("30")}}); err != nil {
		t.Fatal(err)
	}
	if err := service.SaveProjectSandbox(ctx, owner, "", run.ProjectSandboxConfig{Provider: sandbox.ProviderE2B}, "", nil); err != nil {
		t.Fatal(err)
	}
	open()
	close(calls)
	var got []call
	for call := range calls {
		got = append(got, call)
	}
	want := []call{
		{"/sandboxes", 480},
		{"/sandboxes/fixture-box/connect", 90}, {"/sandboxes/fixture-box/timeout", 90},
		{"/sandboxes/fixture-box/connect", 90},
		{"/sandboxes/fixture-box/connect", 30}, {"/sandboxes/fixture-box/timeout", 30},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("E2B requests = %v, want %v", got, want)
	}

	if _, err := app.Update(ctx, []settings.Change{{Key: settings.E2BOnTimeout, Value: new(sandbox.TimeoutKill)}}); err != nil {
		t.Fatal(err)
	}
	api := gin.New()
	rest.Register(api.Group(rest.Prefix), service, app.restSettings(), slog.New(slog.DiscardHandler), rest.DefaultConfig())
	response := performSandboxREST(t, api, auth.WithUser(ctx, auth.User{ID: owner}), http.MethodGet, "/projects/default/sandbox", nil)
	var status struct {
		ActiveOnTimeout string
		Effective       struct{ OnTimeout string }
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &status) != nil ||
		status.ActiveOnTimeout != sandbox.TimeoutPause || status.Effective.OnTimeout != sandbox.TimeoutKill {
		t.Fatalf("incorrect configured or active E2B action: %d %s", response.Code, response.Body)
	}
}

func performSandboxREST(t *testing.T, api http.Handler, ctx context.Context, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	response := performREST(t, api, ctx, method, path, body)
	if response.Code != http.StatusAccepted {
		t.Fatalf("%s %s did not start a peek: %d %s", method, path, response.Code, response.Body)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for response.Code == http.StatusAccepted {
		path := sandboxPeekTestPath(t, response.Body.Bytes())
		response = performREST(t, api, ctx, http.MethodGet, path, nil)
		if ctx.Err() != nil {
			t.Fatalf("poll sandbox operation: %v", ctx.Err())
		}
	}
	return response
}

func sandboxPeekTestPath(t testing.TB, body []byte) string {
	t.Helper()
	var pending struct {
		PeekID string `json:"peekId"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &pending); err != nil || pending.PeekID == "" || pending.Status != "pending" {
		t.Fatalf("invalid pending sandbox response: %s", body)
	}
	return "/sandbox/peek/" + url.PathEscape(pending.PeekID)
}

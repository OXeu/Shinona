package e2b

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

func TestInspectProjectReusesWarmHandle(t *testing.T) {
	fixture := newInspectionFixture(t)
	ctx := t.Context()
	if err := fixture.provider.InspectProject(ctx, fixture.spec, inspectHello); err != nil {
		t.Fatal(err)
	}
	if fixture.connects.Load() != 1 || fixture.reads.Load() != 1 {
		t.Fatalf("cold inspection: connects = %d, reads = %d", fixture.connects.Load(), fixture.reads.Load())
	}
	var readers sync.WaitGroup
	for range 3 {
		readers.Go(func() {
			if err := fixture.provider.InspectProject(ctx, fixture.spec, inspectHello); err != nil {
				t.Errorf("warm inspection: %v", err)
			}
		})
	}
	readers.Wait()
	if fixture.connects.Load() != 1 || fixture.reads.Load() != 4 {
		t.Fatalf("after warm inspections: connects = %d, reads = %d", fixture.connects.Load(), fixture.reads.Load())
	}
}

func TestInspectProjectRetriesWarmTransportFailure(t *testing.T) {
	fixture := newInspectionFixture(t)
	ctx := t.Context()
	if err := fixture.provider.InspectProject(ctx, fixture.spec, inspectHello); err != nil {
		t.Fatal(err)
	}
	var attempts int
	fixture.failRead.Store(true)
	inspect := func(ctx context.Context, ws sandbox.Workspace) error {
		attempts++
		return inspectHello(ctx, ws)
	}
	if err := fixture.provider.InspectProject(ctx, fixture.spec, inspect); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || fixture.connects.Load() != 2 || fixture.reads.Load() != 3 {
		t.Fatalf("attempts = %d, connects = %d, reads = %d", attempts, fixture.connects.Load(), fixture.reads.Load())
	}
	if err := fixture.provider.InspectProject(ctx, fixture.spec, inspectHello); err != nil {
		t.Fatal(err)
	}
	if fixture.connects.Load() != 2 || fixture.reads.Load() != 4 {
		t.Fatalf("after retry: connects = %d, reads = %d", fixture.connects.Load(), fixture.reads.Load())
	}
}

func TestInspectProjectRetriesWarmCommandFailure(t *testing.T) {
	fixture := newInspectionFixture(t)
	ctx := t.Context()
	if err := fixture.provider.InspectProject(ctx, fixture.spec, inspectHello); err != nil {
		t.Fatal(err)
	}
	fixture.failCommand.Store(true)
	var attempts int
	err := fixture.provider.InspectProject(ctx, fixture.spec, func(ctx context.Context, ws sandbox.Workspace) error {
		attempts++
		_, err := ws.Exec(ctx, sandbox.Command{Program: "false"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || fixture.connects.Load() != 2 {
		t.Fatalf("attempts = %d, connects = %d, want 2 of each", attempts, fixture.connects.Load())
	}
}

func TestInspectProjectRetainsWarmHandleOnApplicationError(t *testing.T) {
	fixture := newInspectionFixture(t)
	ctx := t.Context()
	if err := fixture.provider.InspectProject(ctx, fixture.spec, inspectHello); err != nil {
		t.Fatal(err)
	}
	domainErr := errors.New("requested revision is missing")
	tests := []struct {
		name    string
		inspect func(context.Context, sandbox.Workspace) error
		want    string
	}{
		{"nonzero exit", func(ctx context.Context, ws sandbox.Workspace) error {
			result, err := ws.Exec(ctx, sandbox.Command{Program: "false"})
			if err != nil {
				return err
			}
			if result.ExitCode != 1 {
				return fmt.Errorf("unexpected result: %+v", result)
			}
			return domainErr
		}, domainErr.Error()},
		{"large read", func(ctx context.Context, ws sandbox.Workspace) error {
			_, err := ws.ReadFile(ctx, "large.txt")
			return err
		}, "file exceeds 64 KiB"},
		{"large write", func(ctx context.Context, ws sandbox.Workspace) error {
			return ws.WriteFile(ctx, "large.txt", make([]byte, sandbox.MaxFileBytes+1))
		}, "file exceeds 64 KiB"},
		{"invalid path", func(ctx context.Context, ws sandbox.Workspace) error {
			return ws.WriteFile(ctx, "../outside.txt", nil)
		}, "use a file path relative to the workspace"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := fixture.provider.InspectProject(t.Context(), fixture.spec, test.inspect); err == nil || err.Error() != test.want {
				t.Fatalf("inspection returned %v, want %q", err, test.want)
			}
			if err := fixture.provider.InspectProject(t.Context(), fixture.spec, inspectHello); err != nil {
				t.Fatal(err)
			}
			if fixture.connects.Load() != 1 {
				t.Fatalf("connects = %d, want 1", fixture.connects.Load())
			}
		})
	}
}

func TestInspectProjectPersistsWarmExecutionSettings(t *testing.T) {
	fixture := newInspectionFixture(t)
	ctx := t.Context()
	if err := fixture.provider.InspectProject(ctx, fixture.spec, inspectHello); err != nil {
		t.Fatal(err)
	}
	updated := *fixture.provider
	updated.config.WorkspaceUser = "developer"
	if err := updated.InspectProject(ctx, fixture.spec, inspectHello); err != nil {
		t.Fatal(err)
	}
	project, err := updated.loadProject(ctx, fixture.spec)
	if err != nil {
		t.Fatal(err)
	}
	want := workspaceExecution{User: "developer", Directory: "/home/developer"}
	if project.tokens.Execution == nil || *project.tokens.Execution != want {
		t.Fatalf("stored workspace execution is %+v, want %+v", project.tokens.Execution, want)
	}
	if fixture.connects.Load() != 1 {
		t.Fatalf("connects = %d, want 1", fixture.connects.Load())
	}
}

func TestInspectProjectAppliesChangedIdleTimeout(t *testing.T) {
	fixture := newInspectionFixture(t)
	ctx := t.Context()
	if err := fixture.provider.InspectProject(ctx, fixture.spec, inspectHello); err != nil {
		t.Fatal(err)
	}
	updated := fixture.provider.WithIdleTimeout(sandbox.IdleTimeout{After: 30 * time.Second}).(sandbox.ProjectInspector)
	for range 2 {
		if err := updated.InspectProject(ctx, fixture.spec, inspectHello); err != nil {
			t.Fatal(err)
		}
	}
	if fixture.connects.Load() != 2 || fixture.timeouts.Load() != 1 || fixture.reads.Load() != 3 {
		t.Fatalf("connects = %d, timeout updates = %d, reads = %d",
			fixture.connects.Load(), fixture.timeouts.Load(), fixture.reads.Load())
	}
}

func TestDestroyProjectEvictsWarmHandle(t *testing.T) {
	fixture := newInspectionFixture(t)
	ctx := t.Context()
	if err := fixture.provider.InspectProject(ctx, fixture.spec, inspectHello); err != nil {
		t.Fatal(err)
	}
	provider := fixture.provider
	key, timeout := provider.leaseKey(fixture.spec), provider.config.Timeout
	if provider.leases.warmBox(key, "box", timeout) == nil {
		t.Fatal("inspection did not cache the retained sandbox")
	}
	if err := provider.DestroyProject(ctx, fixture.spec, nil); err != nil {
		t.Fatal(err)
	}
	if provider.leases.warmBox(key, "box", timeout) != nil {
		t.Fatal("destroy left a cached sandbox handle")
	}
	if err := provider.InspectProject(ctx, fixture.spec, inspectHello); !errors.Is(err, sandbox.ErrWorkspaceMissing) {
		t.Fatalf("inspect destroyed sandbox: %v", err)
	}
	if fixture.connects.Load() != 1 || fixture.reads.Load() != 1 {
		t.Fatalf("after destroy: connects = %d, reads = %d", fixture.connects.Load(), fixture.reads.Load())
	}
}

func inspectHello(ctx context.Context, ws sandbox.Workspace) error {
	body, err := ws.ReadFile(ctx, "hello.txt")
	if err == nil && string(body) != "hello" {
		return errors.New("unexpected workspace file contents")
	}
	return err
}

type inspectionFixture struct {
	provider    *Provider
	spec        sandbox.Spec
	connects    atomic.Int32
	timeouts    atomic.Int32
	reads       atomic.Int32
	failRead    atomic.Bool
	failCommand atomic.Bool
}

func newInspectionFixture(t *testing.T) *inspectionFixture {
	t.Helper()
	fixture := &inspectionFixture{spec: sandbox.Spec{OwnerID: "owner", ProjectID: "project", Policy: sandbox.Shared}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v2/sandboxes/box/connect", func(w http.ResponseWriter, _ *http.Request) {
		fixture.connects.Add(1)
		fixture.failRead.Store(false)
		fixture.failCommand.Store(false)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"sandboxID":"box","envdVersion":"0.11.0","envdAccessToken":"fixture"}`)
	})
	mux.HandleFunc("POST /sandboxes/box/timeout", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Timeout int }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Timeout != 30 {
			t.Errorf("unexpected timeout request: %+v, %v", body, err)
		}
		fixture.timeouts.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /sandboxes/box", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /envd/files", func(w http.ResponseWriter, r *http.Request) {
		fixture.reads.Add(1)
		if fixture.failRead.Load() {
			http.Error(w, "sandbox paused", http.StatusBadGateway)
			return
		}
		if r.URL.Query().Get("path") == "/root/large.txt" {
			_, _ = io.WriteString(w, strings.Repeat("x", sandbox.MaxFileBytes+1))
			return
		}
		_, _ = io.WriteString(w, "hello")
	})
	mux.HandleFunc("POST /envd/process.Process/Start", func(w http.ResponseWriter, r *http.Request) {
		if fixture.failCommand.Load() {
			http.Error(w, "sandbox paused", http.StatusNotFound)
			return
		}
		request := readStart(t, r)
		beginProcess(t, w)
		if request.Process.Cmd == "sh" {
			processOutput(t, w, "stdout", "/home/developer\n")
			finishProcess(t, w, 0)
			return
		}
		finishProcess(t, w, 1)
	})
	client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			defer r.Body.Close()
		}
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, r)
		return response.Result(), nil
	})}
	store := openStore(t)
	seedWorkspaceOwner(t, store, fixture.spec.OwnerID, fixture.spec.ProjectID)
	config := Config{APIKey: "fixture", APIVersion: "v2", BaseURL: "https://fixture.test", ProxyURL: "https://fixture.test/envd"}
	provider, err := New(config, client, store.E2B)
	if err != nil {
		t.Fatal(err)
	}
	fixture.provider = provider
	tokens := credentials{EnvdToken: "fixture", Timeout: provider.config.Timeout}
	if saved, err := provider.saveProject(t.Context(), fixture.spec, "", "box", tokens); err != nil || !saved {
		t.Fatalf("seed retained sandbox: saved = %v, err = %v", saved, err)
	}
	return fixture
}

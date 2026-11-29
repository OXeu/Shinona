package e2b

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/OXeu/shinona/internal/sandbox"
)

func TestNewE2BWorkspaceDefaultsToRoot(t *testing.T) {
	var discovered atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("POST /sandboxes", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"sandboxID":"root-box","envdVersion":"0.11.0","envdAccessToken":"token"}`)
	})
	mux.HandleFunc("GET /files", func(w http.ResponseWriter, r *http.Request) {
		user, _, _ := r.BasicAuth()
		if user != "root" {
			t.Errorf("workspace user = %q, want root", user)
		}
		if path := r.URL.Query().Get("path"); path != "/root/hello.txt" {
			t.Errorf("workspace path = %q, want /root/hello.txt", path)
		}
		_, _ = io.WriteString(w, "hello")
	})
	mux.HandleFunc("POST /process.Process/Start", func(w http.ResponseWriter, r *http.Request) {
		discovered.Add(1)
		request := readStart(t, r)
		if request.Process.Cmd != "sh" {
			t.Errorf("unexpected discovery command: %+v", request.Process)
		}
		beginProcess(t, w)
		processOutput(t, w, "stdout", "/srv/template\n")
		finishProcess(t, w, 0)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	store := openStore(t)
	seedWorkspaceOwner(t, store, "owner", "project")
	provider, err := New(Config{APIKey: "fixture", BaseURL: server.URL, ProxyURL: server.URL, APIVersion: "v1"}, server.Client(), store.E2B)
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := provider.Acquire(t.Context(), sandbox.Spec{OwnerID: "owner", ProjectID: "project", Policy: sandbox.Shared})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = workspace.Close(t.Context()) }()
	data, err := workspace.ReadFile(t.Context(), "hello.txt")
	if err != nil || string(data) != "hello" {
		t.Fatalf("read: %q, %v", data, err)
	}
	if discovered.Load() != 0 {
		t.Fatalf("directory discovery calls = %d, want 0", discovered.Load())
	}
}

func TestE2BWorkspaceUserOverrideRunsAsConfiguredUser(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /sandboxes", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"sandboxID":"user-box","envdVersion":"0.11.0","envdAccessToken":"token"}`)
	})
	mux.HandleFunc("GET /files", func(w http.ResponseWriter, r *http.Request) {
		user, _, _ := r.BasicAuth()
		if user != "analyst" {
			t.Errorf("workspace user = %q, want analyst", user)
		}
		if path := r.URL.Query().Get("path"); path != "/work/hello.txt" {
			t.Errorf("workspace path = %q, want /work/hello.txt", path)
		}
		_, _ = io.WriteString(w, "hello")
	})
	mux.HandleFunc("POST /process.Process/Start", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("explicit user and directory must not need discovery")
		w.WriteHeader(http.StatusInternalServerError)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	store := openStore(t)
	seedWorkspaceOwner(t, store, "owner", "project")
	provider, err := New(Config{APIKey: "fixture", BaseURL: server.URL, ProxyURL: server.URL, APIVersion: "v1",
		WorkspaceUser: "analyst", WorkDirectory: "/work"}, server.Client(), store.E2B)
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := provider.Acquire(t.Context(), sandbox.Spec{OwnerID: "owner", ProjectID: "project", Policy: sandbox.Shared})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = workspace.Close(t.Context()) }()
	data, err := workspace.ReadFile(t.Context(), "hello.txt")
	if err != nil || string(data) != "hello" {
		t.Fatalf("read: %q, %v", data, err)
	}
}

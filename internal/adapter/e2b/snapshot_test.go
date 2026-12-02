package e2b

import (
	json "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/OXeu/shinona/internal/sandbox"
)

func TestE2BProjectSnapshotCanProvisionNewSandbox(t *testing.T) {
	const ref = "team/shinona-snap-aabb:default"
	const tag = "shinona-snap-aabb"
	mux := http.NewServeMux()
	mux.HandleFunc("POST /sandboxes/source-box/snapshots", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string `json:"name"`
		}
		if err := json.UnmarshalRead(r.Body, &body); err != nil || body.Name != tag || r.Header.Get("Idempotency-Key") != tag {
			t.Errorf("create snapshot payload = %+v, key = %q, err = %v", body, r.Header.Get("Idempotency-Key"), err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"snapshotID":"`+ref+`","names":["`+ref+`"]}`)
	})
	mux.HandleFunc("POST /v2/sandboxes", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			TemplateID string `json:"templateID"`
		}
		if err := json.UnmarshalRead(r.Body, &body); err != nil || body.TemplateID != ref {
			t.Errorf("provision payload = %+v, %v", body, err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"sandboxID":"restored-box","envdVersion":"0.11.0","envdAccessToken":"envd"}`)
	})
	provider, spec := e2bSnapshotFixture(t, mux, "source-box")
	artifact, err := provider.CreateSnapshot(t.Context(), spec, tag)
	if err != nil || artifact != (sandbox.SnapshotArtifact{TemplateRef: ref, SourceSandboxID: "source-box"}) {
		t.Fatalf("capture = %+v, %v", artifact, err)
	}
	spec.ProjectID, spec.Template = "destination", artifact.TemplateRef
	ws, err := provider.Acquire(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestE2BSnapshotDistinguishesMissingSandboxFromUnsupportedRoute(t *testing.T) {
	for _, tt := range []struct {
		label, binding string
		infoStatus     int
		wantErr        error
	}{
		{label: "no binding", wantErr: sandbox.ErrWorkspaceMissing},
		{label: "gone", binding: "source-box", infoStatus: http.StatusNotFound, wantErr: sandbox.ErrWorkspaceMissing},
		{label: "unsupported", binding: "source-box", infoStatus: http.StatusOK, wantErr: sandbox.ErrSnapshotUnsupported},
	} {
		t.Run(tt.label, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("POST /sandboxes/source-box/snapshots", http.NotFound)
			mux.HandleFunc("GET /sandboxes/source-box", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.infoStatus)
				_, _ = io.WriteString(w, `{"sandboxID":"source-box","state":"paused","templateID":"base"}`)
			})
			provider, spec := e2bSnapshotFixture(t, mux, tt.binding)
			if _, err := provider.CreateSnapshot(t.Context(), spec, "shinona-snap-aabb"); !errors.Is(err, tt.wantErr) {
				t.Fatalf("capture error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestE2BDeletesSnapshotAndLeavesBaseTemplate(t *testing.T) {
	var deletes atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /snapshots", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("nextToken") {
		case "":
			w.Header().Set("X-Next-Token", "page-two")
			_, _ = io.WriteString(w, `[{"snapshotID":"other:default"}]`)
		case "page-two":
			_, _ = io.WriteString(w, `[{"snapshotID":"snapshot-id:default","names":["team/saved:default"]}]`)
		default:
			t.Errorf("unexpected page URL %s", r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	mux.HandleFunc("DELETE /templates/snapshot-id:default", func(w http.ResponseWriter, _ *http.Request) {
		deletes.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	provider, _ := e2bSnapshotFixture(t, mux, "")
	if err := provider.DeleteSnapshot(t.Context(), "team/saved:default"); err != nil || deletes.Load() != 1 {
		t.Fatalf("delete saved snapshot = %v, calls = %d", err, deletes.Load())
	}
	if err := provider.DeleteSnapshot(t.Context(), "base"); err != nil || deletes.Load() != 1 {
		t.Fatalf("delete base template = %v, calls = %d", err, deletes.Load())
	}
}

func e2bSnapshotFixture(t *testing.T, handler http.Handler, id string) (*Provider, sandbox.Spec) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	db := openStore(t)
	spec := sandbox.Spec{OwnerID: "owner", ProjectID: "source", Policy: sandbox.Shared, RunID: "operation"}
	seedWorkspaceOwner(t, db, spec.OwnerID, spec.ProjectID)
	seedWorkspaceOwner(t, db, spec.OwnerID, "destination")
	provider, err := New(Config{
		APIKey: "fixture", BaseURL: server.URL, ProxyURL: server.URL, APIVersion: "v2",
		Template: "base", WorkDirectory: "/workspace",
	}, server.Client(), db.E2B)
	if err != nil {
		t.Fatal(err)
	}
	if id != "" {
		saved, err := db.E2B.SaveE2BSandbox(t.Context(), spec.OwnerID, spec.ProjectID, provider.endpoint, "", id, []byte("{}"))
		if err != nil || !saved {
			t.Fatalf("save binding = %t, %v", saved, err)
		}
	}
	return provider, spec
}

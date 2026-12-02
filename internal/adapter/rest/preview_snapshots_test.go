package rest

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"uuid"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/preview"
	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

func TestRESTPreviewPorts(t *testing.T) {
	box := &portScanFixture{output: "1\ntcp 00000000:0BB8 100\nproc 100 node\n"}
	provider := &workspaceFilesProvider{box: box}
	_, router := previewSnapshotRoutes(t, provider, "")
	path := "/sessions/" + createPreviewSession(t, router) + "/preview/ports"

	checkCode(t, perform(t, router, "bob", http.MethodGet, path, nil, 404), "SESSION_NOT_FOUND")
	if provider.inspections != 0 {
		t.Fatal("foreign session reached the workspace")
	}
	list := perform(t, router, "alice", http.MethodGet, path, nil, 200)
	if got, want := list.Body.String(), `{"ports":[{"port":3000,"address":"0.0.0.0","protocol":"tcp","process":"node"}]}`; got != want {
		t.Fatalf("ports response = %s, want %s", got, want)
	}
	box.output = "1\n"
	empty := decode[previewPortsResponse](t, perform(t, router, "alice", http.MethodGet, path, nil, 200))
	if empty.Ports == nil || len(empty.Ports) != 0 {
		t.Fatalf("empty ports response = %+v", empty)
	}
}

func TestRESTPreviewAccess(t *testing.T) {
	const origin = "https://preview.example.test"
	for _, tc := range []struct {
		name, origin, mode, owner, code string
		port, status                    int
		unsupported                     bool
	}{
		{name: "sandboxed", mode: "sandboxed_proxy", owner: "alice", port: 3000, status: 200},
		{name: "isolated", origin: origin, mode: "isolated_origin", owner: "alice", port: 3000, status: 200},
		{name: "invalid", owner: "alice", port: sandbox.EnvdPort, status: 400, code: "INVALID_PREVIEW_PORT"},
		{name: "unsupported", owner: "alice", port: 3000, status: 400, code: "PREVIEW_UNSUPPORTED", unsupported: true},
		{name: "foreign session", owner: "bob", port: 3000, status: 404, code: "SESSION_NOT_FOUND"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var box sandbox.Workspace = previewTargetFixture{}
			if tc.unsupported {
				box = &portScanFixture{}
			}
			provider := &workspaceProjectFixture{box: box}
			_, router := previewSnapshotRoutes(t, provider, tc.origin)
			sessionID := createPreviewSession(t, router)
			path := "/sessions/" + sessionID + "/preview/access"
			response := perform(t, router, tc.owner, http.MethodPost, path, map[string]int{"port": tc.port}, tc.status)
			if tc.code != "" {
				checkCode(t, response, tc.code)
				return
			}
			access := decode[previewAccessResponse](t, response).Access
			if access.Mode != tc.mode || access.Port != tc.port {
				t.Fatalf("preview access = %+v", access)
			}
			if tc.origin == "" {
				want := "/api/preview/v1/sessions/" + sessionID + "/ports/3000/"
				if access.URL != want || !access.ExpiresAt.IsZero() {
					t.Fatalf("sandboxed access = %+v, want URL %s", access, want)
				}
			} else if !strings.HasPrefix(access.URL, origin+"/preview/") || !strings.HasSuffix(access.URL, "/") ||
				access.ExpiresAt.IsZero() {
				t.Fatalf("isolated access = %+v", access)
			}
		})
	}
}

func TestRESTSnapshotLifecycleAndOwnership(t *testing.T) {
	provider := &snapshotProviderFixture{}
	db, router := previewSnapshotRoutes(t, provider, "")
	const list, project = "/snapshots", "/projects/default/snapshots"
	checkEmptySnapshots(t, router, "alice")
	checkCode(t, perform(t, router, "alice", http.MethodPost, project, map[string]string{"name": " "}, 400), "SNAPSHOT_INVALID")

	input := map[string]string{"name": "Build environment", "description": "Tools installed"}
	response := perform(t, router, "alice", http.MethodPost, project, input, 201)
	snapshot := decode[snapshotResponse](t, response).Snapshot
	if snapshot.ID == "" || snapshot.OwnerID != "alice" || snapshot.ProjectID != "" || snapshot.Name != input["name"] ||
		snapshot.Description != input["description"] || snapshot.Provider != "fixture" || snapshot.TemplateRef != "fixture:snapshot" ||
		snapshot.SourceSandboxID != "source-box" || snapshot.SizeBytes != 128 || snapshot.CreatedAt.IsZero() {
		t.Fatalf("created snapshot = %+v", snapshot)
	}
	if provider.source.OwnerID != "alice" || provider.source.ProjectID != "" {
		t.Fatalf("capture source = %+v", provider.source)
	}
	items := decode[snapshotsResponse](t, perform(t, router, "alice", http.MethodGet, list, nil, 200)).Snapshots
	if len(items) != 1 || items[0] != snapshot {
		t.Fatalf("listed snapshots = %+v, want %+v", items, snapshot)
	}
	checkEmptySnapshots(t, router, "bob")

	resource, apply := list+"/"+snapshot.ID, project+"/"+snapshot.ID+"/apply"
	checkCode(t, perform(t, router, "bob", http.MethodPost, apply, nil, 404), "SNAPSHOT_NOT_FOUND")
	checkCode(t, perform(t, router, "bob", http.MethodDelete, resource, nil, 404), "SNAPSHOT_NOT_FOUND")
	if provider.deleted != "" {
		t.Fatalf("foreign delete reached provider with %q", provider.deleted)
	}
	perform(t, router, "alice", http.MethodPost, apply, nil, 204)
	config, err := db.Projects.ProjectSandboxConfig(t.Context(), "alice", "")
	if err != nil || config == nil || config.Template != snapshot.TemplateRef || config.Provider != snapshot.Provider {
		t.Fatalf("applied sandbox config = %+v, %v", config, err)
	}
	perform(t, router, "alice", http.MethodDelete, resource, nil, 204)
	if provider.deleted != snapshot.TemplateRef {
		t.Fatalf("provider deleted %q, want %q", provider.deleted, snapshot.TemplateRef)
	}
	checkEmptySnapshots(t, router, "alice")
}

func TestRESTSnapshotQuotaAndUnsupported(t *testing.T) {
	db, router := previewSnapshotRoutes(t, &workspaceProjectFixture{}, "")
	const path = "/projects/default/snapshots"
	input := map[string]string{"name": "New snapshot"}
	checkCode(t, perform(t, router, "alice", http.MethodPost, path, input, 400), "SNAPSHOT_UNSUPPORTED")
	for range run.MaxSnapshotsPerAccount {
		_, err := db.Snapshots.CreateSnapshot(t.Context(), run.SandboxSnapshot{
			OwnerID: "alice", Name: "Existing snapshot", Provider: "fixture", TemplateRef: "fixture:snapshot", SourceSandboxID: "source-box",
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	checkCode(t, perform(t, router, "alice", http.MethodPost, path, input, 409), "SNAPSHOT_QUOTA")
	checkCode(t, perform(t, router, "bob", http.MethodPost, path, input, 400), "SNAPSHOT_UNSUPPORTED")
}

func previewSnapshotRoutes(t *testing.T, provider sandbox.Provider, origin string) (*sqlstore.Database, *gin.Engine) {
	t.Helper()
	db, _ := restFixture(t)
	resolve := func(context.Context, string, string) (run.Target, error) {
		return run.Target{Name: "fixture", Provider: provider}, nil
	}
	service := run.NewService(db.RunStores(), resolve, func() string { return uuid.New().String() },
		&run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
	config := DefaultConfig()
	config.Preview = &preview.Service{Inspector: service, PreviewOrigin: origin}
	router := gin.New()
	Register(router.Group(Prefix), service, fixtureSettings(), slog.New(slog.DiscardHandler), config)
	return db, router
}

func createPreviewSession(t *testing.T, router *gin.Engine) string {
	t.Helper()
	session := decode[sessionSummary](t, perform(t, router, "alice", http.MethodPost, "/sessions", map[string]string{}, 201))
	return session.ID
}

func checkEmptySnapshots(t *testing.T, router *gin.Engine, owner string) {
	t.Helper()
	snapshots := decode[snapshotsResponse](t, perform(t, router, owner, http.MethodGet, "/snapshots", nil, 200)).Snapshots
	if snapshots == nil || len(snapshots) != 0 {
		t.Fatalf("empty snapshots for %s = %+v", owner, snapshots)
	}
}

type portScanFixture struct {
	sandbox.Workspace
	output string
}

func (w *portScanFixture) Exec(context.Context, sandbox.Command) (sandbox.Result, error) {
	return sandbox.Result{Stdout: w.output}, nil
}

func (*portScanFixture) Close(context.Context) error { return nil }

type previewTargetFixture struct{ sandbox.Workspace }

func (previewTargetFixture) Close(context.Context) error { return nil }

func (previewTargetFixture) PreviewTarget(context.Context, int) (sandbox.PreviewTarget, error) {
	return sandbox.PreviewTarget{TargetURL: &url.URL{Scheme: "http", Host: "127.0.0.1:3000"}}, nil
}

type snapshotProviderFixture struct {
	sandbox.ManagedProjectProvider
	source  sandbox.Spec
	deleted string
}

func (p *snapshotProviderFixture) CreateSnapshot(_ context.Context, spec sandbox.Spec, _ string) (sandbox.SnapshotArtifact, error) {
	p.source = spec
	return sandbox.SnapshotArtifact{SourceSandboxID: "source-box", TemplateRef: "fixture:snapshot", SizeBytes: 128}, nil
}

func (p *snapshotProviderFixture) DeleteSnapshot(_ context.Context, ref string) error {
	p.deleted = ref
	return nil
}

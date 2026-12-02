package rest

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

func TestSessionArtifactsMetadataAndOwnership(t *testing.T) {
	db, router, provider, session := workspaceFileRoutes(t, nil)
	path := "/sessions/" + session + "/artifacts"
	if got := decode[sessionArtifactsResponse](t, perform(t, router, "alice", http.MethodGet, path, nil, 200)); got.Artifacts == nil ||
		len(got.Artifacts) != 0 {
		t.Fatalf("empty session artifacts = %+v", got)
	}
	item := storeRESTArtifact(t, db, session, "report.csv", "text/csv", 3, []byte("a,b"))
	list := decode[sessionArtifactsResponse](t, perform(t, router, "alice", http.MethodGet, path, nil, 200))
	if len(list.Artifacts) != 1 || list.Artifacts[0].ID != item.ID {
		t.Fatalf("session artifacts = %+v", list)
	}
	resource := "/artifacts/" + item.ID
	response := perform(t, router, "alice", http.MethodGet, resource, nil, 200)
	if got := decode[artifactResponse](t, response).Artifact; got.ID != item.ID || got.SessionID != session ||
		got.Name != item.Name || !got.Persisted || got.SizeBytes != item.SizeBytes {
		t.Fatalf("artifact metadata = %+v", got)
	}
	checkCode(t, perform(t, router, "bob", http.MethodGet, path, nil, 404), "SESSION_NOT_FOUND")
	for _, path := range []string{resource, resource + "/download"} {
		checkCode(t, perform(t, router, "bob", http.MethodGet, path, nil, 404), "ARTIFACT_NOT_FOUND")
	}
	if provider.opens != 0 || provider.inspections != 0 {
		t.Fatal("metadata or unauthorized requests reached the workspace")
	}
}

func TestPersistedArtifactDownloads(t *testing.T) {
	db, router, provider, session := workspaceFileRoutes(t, nil)
	for _, tc := range []struct{ name, mediaType, body, query, disposition string }{
		{"report.csv", "text/csv", "one,two", "", "attachment"},
		{"报告.csv", "text/csv; charset=utf-8", "one,two", "?inline=1", "inline"},
		{"image.svg", "image/svg+xml", "<svg/>", "?inline=1", "attachment"},
		{"site.html", "text/html", "<html></html>", "?inline=1", "attachment"},
		{"source.js", "application/javascript", "console.log(1)", "?inline=1", "attachment"},
		{"binary", "invalid; ?!", "binary", "?inline=1", "attachment"},
	} {
		body := []byte(tc.body)
		item := storeRESTArtifact(t, db, session, tc.name, tc.mediaType, int64(len(body)), body)
		response := perform(t, router, "alice", http.MethodGet, "/artifacts/"+item.ID+"/download"+tc.query, nil, 200)
		mediaType, _, _ := strings.Cut(tc.mediaType, ";")
		if mediaType == "invalid" {
			mediaType = "application/octet-stream"
		}
		checkDownload(t, response, mediaType, tc.disposition, tc.name, body)
	}
	if provider.opens != 0 || provider.inspections != 0 {
		t.Fatal("persisted downloads reached the workspace")
	}
}

func TestLiveArtifactDownloads(t *testing.T) {
	data := bytes.Repeat([]byte{0, 0xff, 1, 0x80}, sandbox.MaxFileBytes/4+1)
	ws := &artifactWorkspaceFixture{data: data}
	db, router, provider, session := workspaceFileRoutes(t, ws)
	item := storeRESTArtifact(t, db, session, "live.bin", "application/octet-stream", int64(len(data)), nil)
	path := "/artifacts/" + item.ID + "/download?inline=1"
	response := perform(t, router, "alice", http.MethodGet, path, nil, 200)
	checkDownload(t, response, item.MediaType, "attachment", item.Name, data)
	if ws.reads != 2 || provider.inspections != 1 || provider.opens != 0 {
		t.Fatalf("live artifact reads = %d, shared leases = %d, exclusive leases = %d", ws.reads, provider.inspections, provider.opens)
	}

	for _, tc := range []struct {
		name       string
		size       int
		exitOnRead int
		status     int
		code       string
	}{
		{"size changed", len(data) - 1, 0, 410, "ARTIFACT_EXPIRED"},
		{"file gone", len(data), 42, 410, "ARTIFACT_EXPIRED"},
		{"invalid read", len(data), 1, 400, "ARTIFACT_INVALID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws.data, ws.exitOnRead = data[:tc.size], tc.exitOnRead
			response := perform(t, router, "alice", http.MethodGet, path, nil, tc.status)
			checkCode(t, response, tc.code)
			if response.Header().Get("Content-Disposition") != "" || response.Header().Get("Content-Length") != "" {
				t.Errorf("error response retained download headers: %v", response.Header())
			}
		})
	}
}

func storeRESTArtifact(t *testing.T, db *sqlstore.Database, session, name, mediaType string, size int64, data []byte) run.Artifact {
	t.Helper()
	item, err := db.Artifacts.CreateArtifact(t.Context(), run.Artifact{
		OwnerID: "alice", SessionID: session, TurnID: "artifact-turn", Path: name, Name: name,
		MediaType: mediaType, SizeBytes: size, Persisted: data != nil,
	}, data)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

type artifactWorkspaceFixture struct {
	sandbox.Workspace
	data       []byte
	reads      int
	exitOnRead int
}

func (w *artifactWorkspaceFixture) Exec(_ context.Context, cmd sandbox.Command) (sandbox.Result, error) {
	if cmd.Program != "sh" || len(cmd.Args) != 7 || cmd.Args[2] != "shinona-artifact" || cmd.Args[3] != "live.bin" {
		return sandbox.Result{}, fmt.Errorf("unexpected artifact read: %v", cmd.Args)
	}
	fingerprint := strconv.Itoa(len(w.data)) + ":fingerprint"
	if cmd.Args[4] == "" {
		return sandbox.Result{Stdout: fingerprint}, nil
	}
	if w.exitOnRead != 0 {
		return sandbox.Result{ExitCode: w.exitOnRead}, nil
	}
	index, err := strconv.Atoi(cmd.Args[6])
	start := index * sandbox.MaxFileBytes
	if err != nil || start < 0 || start >= len(w.data) || cmd.Args[4] != fingerprint {
		return sandbox.Result{}, fmt.Errorf("unexpected live artifact block: %v", cmd.Args[4:])
	}
	w.reads++
	return sandbox.Result{Stdout: string(w.data[start:min(start+sandbox.MaxFileBytes, len(w.data))])}, nil
}

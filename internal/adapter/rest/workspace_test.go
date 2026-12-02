package rest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/workspace"
)

func TestWorkspaceChangesPeekOnlyReadsMemory(t *testing.T) {
	started := make(chan sandbox.Command, 1)
	release := make(chan struct{})
	var calls atomic.Int32
	box := peekWorkspaceFixture{exec: func(ctx context.Context, cmd sandbox.Command) (sandbox.Result, error) {
		if calls.Add(1) != 1 {
			return sandbox.Result{}, errors.New("workspace ran the command more than once")
		}
		started <- cmd
		select {
		case <-release:
			return sandbox.Result{Stdout: "\x00main\x000\x002 1\x00 M patch.txt\x00\x00"}, nil
		case <-ctx.Done():
			return sandbox.Result{}, ctx.Err()
		}
	}}
	router, session := newPeekWorkspace(t, box)
	path := "/sessions/" + session.ID + "/workspace/changes"
	id := pendingID(t, perform(t, router, "alice", http.MethodGet, path, nil, http.StatusAccepted))
	select {
	case cmd := <-started:
		if cmd.Program != "sh" || len(cmd.Args) < 3 {
			t.Fatalf("workspace command program = %q with %d arguments", cmd.Program, len(cmd.Args))
		}
		if len(cmd.Args) < 4 || cmd.Args[2] != "shinona-changes" || cmd.Args[3] != "src" {
			t.Fatalf("expected a direct batched changes command in src, got %q", cmd.Args[2])
		}
	case <-time.After(5 * time.Second):
		t.Fatal("workspace command did not start")
	}

	checkTiming := func(response *httptest.ResponseRecorder) {
		t.Helper()
		if metrics := response.Header().Values("Server-Timing"); len(metrics) != 1 || !strings.HasPrefix(metrics[0], "app;dur=") {
			t.Errorf("peek recorded business phases: %v", metrics)
		}
	}
	timed := httpserver.ServerTiming(router)
	foreign := pollPeek(t.Context(), timed, "bob", id)
	expectPeekMissing(t, foreign)
	checkTiming(foreign)
	response := make(chan *httptest.ResponseRecorder, 1)
	go func() { response <- pollPeek(t.Context(), timed, "alice", id) }()
	select {
	case pending := <-response:
		if got := pendingID(t, pending); got != id {
			t.Fatalf("pending ID = %q, want %q", got, id)
		}
		checkTiming(pending)
	case <-time.After(time.Second):
		t.Fatal("peek blocked on the in-flight workspace command")
	}
	close(release)

	final := awaitPeek(t, timed, "alice", id)
	if final.Code != http.StatusOK {
		t.Fatalf("workspace result: %d %s", final.Code, final.Body)
	}
	checkTiming(final)
	changes := decode[workspaceChangesResponse](t, final)
	if changes.Branch != "main" || changes.Selection.Root != "src" || len(changes.Entries) != 1 ||
		changes.Entries[0].Path != "patch.txt" || changes.Additions != 2 || changes.Deletions != 1 {
		t.Fatalf("incorrect workspace changes: %+v", changes)
	}
	expectPeekMissing(t, pollPeek(t.Context(), timed, "alice", id))
	if count := calls.Load(); count != 1 {
		t.Errorf("workspace commands = %d, want 1", count)
	}
}

func TestWorkspaceCommitRejectsAStaleSelection(t *testing.T) {
	ctx := t.Context()
	repo, _ := restFixture(t)
	service := fixtureService(repo.RunStores())
	const owner = "alice"
	project, err := service.CreateProject(ctx, owner, "removing")
	if err != nil {
		t.Fatal(err)
	}
	moving, err := service.CreateSession(ctx, owner, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	fallback, err := service.CreateSession(ctx, owner, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Projects.SetWorkspaceRoot(ctx, owner, moving.ID, project.ID, "default-repo"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Projects.SetWorkspaceRoot(ctx, owner, fallback.ID, "", "default-repo"); err != nil {
		t.Fatal(err)
	}
	stores := repo.RunStores()
	sessions := &movingWorkspaceSession{SessionRepository: stores.Sessions}
	stores.Sessions = sessions
	box := &commitWorkspaceFixture{}
	provider := &workspaceProjectFixture{box: box, projectID: project.ID}
	resolve := func(context.Context, string, string) (run.Target, error) { return run.Target{Provider: provider}, nil }
	newID := func() string { return uuid.New().String() }
	service = run.NewService(stores, resolve, newID, &run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
	router := gin.New()
	Register(router.Group(Prefix), service, fixtureSettings(), slog.New(slog.DiscardHandler), DefaultConfig())
	path := "/sessions/" + moving.ID + "/workspace/"
	request := map[string]any{"message": "save work", "paths": []string{"patch.txt"}}
	rejectCommit := func() {
		t.Helper()
		before := box.commands
		var response *httptest.ResponseRecorder
		if request["selection"] == nil {
			response = perform(t, router, owner, http.MethodPost, path+"commits", request, http.StatusConflict)
		} else {
			response = performPeek(t, router, owner, http.MethodPost, path+"commits", request, http.StatusConflict)
		}
		checkCode(t, response, "WORKSPACE_SELECTION_CHANGED")
		if box.commands != before {
			t.Fatal("ran Git before checking the workspace selection")
		}
	}
	readChanges := func() workspaceChangesResponse {
		t.Helper()
		return decode[workspaceChangesResponse](t, performPeek(t, router, owner, http.MethodGet, path+"changes", nil, http.StatusOK))
	}
	listed := readChanges()
	if listed.Selection != (workspaceSelection{ProjectID: project.ID, Root: "default-repo"}) {
		t.Fatalf("wrong initial workspace selection: %+v", listed)
	}
	request["selection"] = listed.Selection
	sessions.move = func(ctx context.Context) error { return repo.Projects.RemoveProject(ctx, owner, project.ID) }
	provider.projectID = ""
	rejectCommit()

	listed = readChanges()
	if listed.Selection != (workspaceSelection{Root: "default-repo"}) {
		t.Fatalf("changes did not include the leased workspace selection: %+v", listed)
	}
	request["selection"] = listed.Selection
	if err := repo.Projects.SetWorkspaceRoot(ctx, owner, fallback.ID, "", "other-repo"); err != nil {
		t.Fatal(err)
	}
	rejectCommit()
	delete(request, "selection")
	rejectCommit()
	if err := repo.Projects.SetWorkspaceRoot(ctx, owner, fallback.ID, "", "default-repo"); err != nil {
		t.Fatal(err)
	}
	request["selection"] = listed.Selection
	response := performPeek(t, router, owner, http.MethodPost, path+"commits", request, http.StatusCreated)
	if got := decode[string](t, response); got != "abcd123" || !box.committed {
		t.Fatalf("unexpected commit result: %q", got)
	}
}

func TestWorkspaceFilesKeepSessionOwnershipChecks(t *testing.T) {
	repo, router := restFixture(t)
	service := fixtureService(repo.RunStores())
	session, err := service.CreateSession(t.Context(), "alice", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"alice", "bob"} {
		id := session.ID
		if owner == "alice" {
			id = uuid.New().String()
		}
		prefix := "/sessions/" + id + "/workspace/"
		for _, route := range []string{"changes", "history", "files?path=.", "preview?path=file.txt"} {
			response := perform(t, router, owner, http.MethodGet, prefix+route, nil, http.StatusNotFound)
			checkCode(t, response, "SESSION_NOT_FOUND")
		}
		for _, root := range []string{"src", "."} {
			body := gin.H{"root": root}
			response := perform(t, router, owner, http.MethodPut, prefix+"root", body, http.StatusNotFound)
			checkCode(t, response, "SESSION_NOT_FOUND")
		}
		response := perform(t, router, owner, http.MethodPost, prefix+"commits",
			gin.H{"message": "save", "paths": []string{"patch.txt"}, "selection": workspaceSelection{}}, http.StatusNotFound)
		checkCode(t, response, "SESSION_NOT_FOUND")
	}
}

func TestWorkspaceRootPeekPersistsAfterValidation(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	box := peekWorkspaceFixture{exec: func(ctx context.Context, cmd sandbox.Command) (sandbox.Result, error) {
		if calls.Add(1) != 1 || cmd.Program != "sh" || len(cmd.Args) != 4 || cmd.Args[2] != "shinona-root" || cmd.Args[3] != "new-root" {
			return sandbox.Result{}, fmt.Errorf("unexpected root command: %s %q", cmd.Program, cmd.Args)
		}
		close(started)
		select {
		case <-release:
			return sandbox.Result{}, nil
		case <-ctx.Done():
			return sandbox.Result{}, ctx.Err()
		}
	}}
	router, session := newPeekWorkspace(t, box)
	path := "/sessions/" + session.ID + "/workspace/root"
	wantStoredRoot := func(want string) {
		t.Helper()
		if got := decode[string](t, perform(t, router, "alice", http.MethodGet, path, nil, http.StatusOK)); got != want {
			t.Fatalf("stored root = %q, want %q", got, want)
		}
	}
	request := map[string]string{"root": "new-root"}
	id := pendingID(t, perform(t, router, "alice", http.MethodPut, path, request, http.StatusAccepted))
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("root validation did not start")
	}
	pendingID(t, pollPeek(t.Context(), router, "alice", id))
	wantStoredRoot("src")
	close(release)
	response := awaitPeek(t, router, "alice", id)
	if response.Code != http.StatusOK || decode[string](t, response) != "new-root" {
		t.Fatalf("root update: %d %s", response.Code, response.Body)
	}
	wantStoredRoot("new-root")
	response = performPeek(t, router, "alice", http.MethodPut, path, map[string]string{"root": "."}, http.StatusOK)
	if decode[string](t, response) != "" || calls.Load() != 1 {
		t.Fatalf("reset returned %s after %d total sandbox commands, want an empty root and one command", response.Body, calls.Load())
	}
	wantStoredRoot("")
}

func TestSandboxPeekValidatesRequestsBeforeStarting(t *testing.T) {
	box := peekWorkspaceFixture{exec: func(context.Context, sandbox.Command) (sandbox.Result, error) {
		t.Error("invalid input reached the workspace")
		return sandbox.Result{}, workspace.ErrPath
	}}
	router, session := newPeekWorkspace(t, box)
	path := "/sessions/" + session.ID + "/workspace/"
	badPath := url.QueryEscape("../outside")
	for _, test := range []struct {
		method, path, code string
		body               any
		status             int
	}{
		{http.MethodGet, path + "files?path=" + badPath, "WORKSPACE_INVALID_PATH", nil, http.StatusBadRequest},
		{http.MethodGet, path + "preview?path=" + badPath, "WORKSPACE_INVALID_PATH", nil, http.StatusBadRequest},
		{http.MethodGet, path + "preview?diff=true&revision=HEAD", "WORKSPACE_INVALID_PATH", nil, http.StatusBadRequest},
		{http.MethodGet, path + "preview?diff=true&path=file.txt&revision=HEAD", "WORKSPACE_INVALID_PATH", nil, http.StatusBadRequest},
		{http.MethodPut, path + "root", "WORKSPACE_INVALID_ROOT", gin.H{"root": "../outside"}, http.StatusBadRequest},
		{http.MethodPost, path + "commits", "WORKSPACE_SELECTION_CHANGED", gin.H{}, http.StatusConflict},
		{http.MethodDelete, "/projects/default/sandbox?provider=e2b", "INVALID_PROJECT_SANDBOX", nil, http.StatusBadRequest},
		{http.MethodPost, "/projects/default/sandbox/recreate?sandboxId=box", "INVALID_PROJECT_SANDBOX", nil, http.StatusBadRequest},
		{http.MethodPut, "/projects/default/sandbox/config", "INVALID_PROJECT_SANDBOX",
			gin.H{"expected": gin.H{}}, http.StatusBadRequest},
	} {
		response := perform(t, router, "alice", test.method, test.path, test.body, test.status)
		checkCode(t, response, test.code)
	}
}

func TestWorkspacePeekConsumesFailedOperations(t *testing.T) {
	for _, test := range []struct {
		name, code string
		status     int
		result     sandbox.Result
		err        error
	}{
		{"execution failed", "SERVICE_UNAVAILABLE", http.StatusInternalServerError, sandbox.Result{}, errors.New("connection lost")},
		{"no repository", "WORKSPACE_NO_REPOSITORY", http.StatusBadRequest, sandbox.Result{ExitCode: 10}, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			box := peekWorkspaceFixture{exec: func(context.Context, sandbox.Command) (sandbox.Result, error) {
				return test.result, test.err
			}}
			router, session := newPeekWorkspace(t, box)
			path := "/sessions/" + session.ID + "/workspace/changes"
			id := pendingID(t, perform(t, router, "alice", http.MethodGet, path, nil, http.StatusAccepted))
			response := awaitPeek(t, router, "alice", id)
			if response.Code != test.status {
				t.Fatalf("workspace failure: %d %s", response.Code, response.Body)
			}
			checkCode(t, response, test.code)
			expectPeekMissing(t, pollPeek(t.Context(), router, "alice", id))
		})
	}
}

type movingWorkspaceSession struct {
	run.SessionRepository
	move func(context.Context) error
}

func (r *movingWorkspaceSession) SessionProject(ctx context.Context, owner, id string) (string, error) {
	if move := r.move; move != nil {
		r.move = nil
		if err := move(ctx); err != nil {
			return "", err
		}
	}
	return r.SessionRepository.SessionProject(ctx, owner, id)
}

type workspaceProjectFixture struct {
	sandbox.ProjectProvider
	box       sandbox.Workspace
	projectID string
}

func (p *workspaceProjectFixture) OpenProject(_ context.Context, spec sandbox.Spec) (sandbox.Workspace, error) {
	if spec.ProjectID != p.projectID {
		return nil, fmt.Errorf("workspace acquired for project %q instead of %q", spec.ProjectID, p.projectID)
	}
	return p.box, nil
}

type commitWorkspaceFixture struct {
	sandbox.Workspace
	committed bool
	commands  int
}

func (b *commitWorkspaceFixture) Close(context.Context) error { return nil }

func (b *commitWorkspaceFixture) Exec(_ context.Context, cmd sandbox.Command) (sandbox.Result, error) {
	b.commands++
	if cmd.Program != "sh" || len(cmd.Args) < 4 || cmd.Args[3] != "default-repo" {
		return sandbox.Result{}, fmt.Errorf("Git called in the wrong workspace directory: %q", cmd.Args)
	}
	switch {
	case cmd.Args[2] == "shinona-changes":
		return sandbox.Result{Stdout: "\x00main\x000\x001 0\x00 M patch.txt\x00\x00"}, nil
	case slices.Contains(cmd.Args, "--show-prefix"):
		return sandbox.Result{Stdout: "true\n\n"}, nil
	case slices.Contains(cmd.Args, "symbolic-ref"):
		return sandbox.Result{Stdout: "main\n"}, nil
	case slices.Contains(cmd.Args, "status"):
		return sandbox.Result{Stdout: " M patch.txt\x00"}, nil
	case slices.Contains(cmd.Args, "--verify") && slices.Contains(cmd.Args, "HEAD"):
		return sandbox.Result{}, nil
	case slices.Contains(cmd.Args, "--numstat"):
		return sandbox.Result{Stdout: "1\t0\tpatch.txt\n"}, nil
	case slices.Contains(cmd.Args, "--only"):
		b.committed = true
		return sandbox.Result{}, nil
	case slices.Contains(cmd.Args, "--short") && b.committed:
		return sandbox.Result{Stdout: "abcd123\n"}, nil
	default:
		return sandbox.Result{}, fmt.Errorf("unexpected Git arguments: %q", cmd.Args)
	}
}

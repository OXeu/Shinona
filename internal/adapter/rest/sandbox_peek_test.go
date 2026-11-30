package rest

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/settings"
	"github.com/OXeu/shinona/internal/workspace"
)

const peekPath = "/sandbox/peek/"

func performPeek(t *testing.T, router http.Handler, owner, method, path string, body any, want int) *httptest.ResponseRecorder {
	t.Helper()
	id := pendingID(t, perform(t, router, owner, method, path, body, http.StatusAccepted))
	response := awaitPeek(t, router, owner, id)
	if response.Code != want {
		t.Fatalf("%s %s peek: got %d, want %d: %s", method, path, response.Code, want, response.Body)
	}
	return response
}

func awaitPeek(t *testing.T, router http.Handler, owner, id string) *httptest.ResponseRecorder {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; {
		response := pollPeek(t.Context(), router, owner, id)
		if response.Code != http.StatusAccepted {
			return response
		}
		if pendingID(t, response) != id || time.Now().After(deadline) {
			t.Fatalf("peek did not complete: %s", response.Body)
		}
		time.Sleep(time.Millisecond)
	}
}

func pollPeek(ctx context.Context, router http.Handler, owner, id string) *httptest.ResponseRecorder {
	request := httptest.NewRequestWithContext(auth.WithUser(ctx, auth.User{ID: owner}), http.MethodGet, Prefix+peekPath+id, nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

func pendingID(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	if response.Code != http.StatusAccepted {
		t.Fatalf("want pending response, got %d: %s", response.Code, response.Body)
	}
	pending := decode[peekPending](t, response)
	if pending.ID == "" || pending.Status != "pending" {
		t.Fatalf("invalid pending response: %s", response.Body)
	}
	return pending.ID
}

func expectPeekMissing(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()
	if response.Code != http.StatusNotFound ||
		response.Body.String() != `{"message":"Sandbox peek operation was not found."}` {
		t.Fatalf("unexpected missing response: %d %s", response.Code, response.Body)
	}
	checkCode(t, response, "PEEK_NOT_FOUND")
}

func TestSandboxPeekDetachesRequestAndScopesResult(t *testing.T) {
	lifetime, stop := context.WithCancel(t.Context())
	defer stop()
	started := make(chan auth.User, 1)
	app := peekSSHApplication{test: func(ctx context.Context, _ settings.SSHServer) error {
		started <- auth.CurrentUser(ctx)
		<-ctx.Done()
		return settings.Invalid("SSH_CONNECTION_FAILED", ctx.Err().Error())
	}}
	logger := slog.New(slog.DiscardHandler)
	config := DefaultConfig()
	config.Lifetime = lifetime
	router := gin.New()
	Register(router.Group(Prefix), nil, app, logger, config)
	ctx, cancel := context.WithCancel(auth.WithUser(t.Context(), auth.User{ID: "alice", Email: "alice@example.test"}))
	defer cancel()
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, Prefix+"/settings/ssh/connection-test", strings.NewReader("{}"))
	request.Header.Set("Content-Type", "application/json")
	id := pendingID(t, serve(t, router, request, http.StatusAccepted))
	cancel()
	select {
	case user := <-started:
		if user.ID != "alice" || user.Email != "alice@example.test" {
			t.Fatalf("detached user = %+v", user)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SSH check did not start")
	}
	if got := pendingID(t, pollPeek(t.Context(), router, "alice", id)); got != id {
		t.Fatalf("pending ID = %q, want %q", got, id)
	}
	expectPeekMissing(t, pollPeek(t.Context(), router, "bob", id))
	expectPeekMissing(t, pollPeek(t.Context(), router, "alice", uuid.NewString()))
	other := gin.New()
	Register(other.Group(Prefix), nil, app, logger, config)
	expectPeekMissing(t, pollPeek(t.Context(), other, "alice", id))

	stop()
	response := awaitPeek(t, router, "alice", id)
	if response.Code != http.StatusBadGateway ||
		response.Body.String() != `{"code":"SSH_CONNECTION_FAILED","message":"invalid settings: context canceled"}`+"\n" {
		t.Fatalf("SSH failure response: %d %s", response.Code, response.Body)
	}
	checkCode(t, response, "SSH_CONNECTION_FAILED")
	expectPeekMissing(t, pollPeek(t.Context(), router, "alice", id))
}

type peekSSHApplication struct {
	fixtureApplication
	test func(context.Context, settings.SSHServer) error
}

func (app peekSSHApplication) TestSSHServer(ctx context.Context, server settings.SSHServer) error {
	return app.test(ctx, server)
}

func TestSandboxPeekFinalResponseIsConsumedOnce(t *testing.T) {
	for _, test := range []struct {
		name, body, code string
		result           peekResult
		want             int
	}{
		{"ok", `{"root":"src"}`, "", peekResult{status: http.StatusOK, body: gin.H{"root": "src"}}, http.StatusOK},
		{"created", `"abcd123"`, "", peekResult{status: http.StatusCreated, body: "abcd123"}, http.StatusCreated},
		{"no content", "", "", peekResult{status: http.StatusNoContent}, http.StatusNoContent},
		{"workspace busy", "", "WORKSPACE_BUSY",
			peekResult{err: (&handler{}).workspaceError(run.ErrWorkspaceBusy)}, http.StatusConflict},
		{"no repository", "", "WORKSPACE_NO_REPOSITORY",
			peekResult{err: (&handler{}).workspaceError(workspace.ErrRepository)}, http.StatusBadRequest},
		{"sandbox changed", "", "PROJECT_SANDBOX_CHANGED",
			peekResult{err: (&handler{}).apiError(sandbox.ErrProjectChanged)}, http.StatusConflict},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := &handler{sandboxPeeks: newSandboxPeekStore(t.Context())}
			router := gin.New()
			router.POST(Prefix+"/start", func(c *gin.Context) {
				r.startSandboxPeek(c, func(context.Context, string) (peekResult, *durableWorkspacePeek) {
					return test.result, nil
				})
			})
			router.GET(Prefix+peekPath+":peekId", r.PeekSandbox)
			id := pendingID(t, perform(t, router, "alice", http.MethodPost, "/start", nil, http.StatusAccepted))
			r.sandboxPeeks.mu.Lock()
			ready := r.sandboxPeeks.entries[id].ready
			r.sandboxPeeks.mu.Unlock()
			waitPeekSignal(t, ready)

			const concurrent = 8
			var wg sync.WaitGroup
			responses := make(chan *httptest.ResponseRecorder, concurrent)
			for range concurrent {
				wg.Go(func() { responses <- pollPeek(t.Context(), router, "alice", id) })
			}
			wg.Wait()
			close(responses)
			completions := 0
			for response := range responses {
				if response.Code == http.StatusNotFound {
					expectPeekMissing(t, response)
					continue
				}
				completions++
				if response.Code != test.want || response.Header().Get("X-Shinona-Error-Code") != test.code {
					t.Fatalf("unexpected final response: %d, %s", response.Code, response.Body)
				}
				wantBody := test.body
				if test.result.err != nil && wantBody == "" {
					wantBody = fmt.Sprintf("{\"code\":%q,\"message\":%q}\n", test.code, test.result.err.Error())
				}
				if response.Body.String() != wantBody {
					t.Fatalf("final body = %q, want %q", response.Body, wantBody)
				}
			}
			if completions != 1 {
				t.Fatalf("final response delivered %d times", completions)
			}
		})
	}
}

func TestSandboxPeekProbesDurableChangesOnDemand(t *testing.T) {
	const output = "\x00main\x000\x002 1\x00 M patch.txt\x00\x00"
	started, probing, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var probes atomic.Int32
	var directory string
	box := peekWorkspaceFixture{exec: func(ctx context.Context, cmd sandbox.Command) (sandbox.Result, error) {
		switch cmd.Args[2] {
		case "durable-start":
			if cmd.Args[8] != "shinona-changes" || cmd.Args[9] != "src" {
				return sandbox.Result{}, fmt.Errorf("unexpected changes command: %q, %q", cmd.Args[8], cmd.Args[9])
			}
			directory = cmd.Args[3]
			close(started)
			return sandbox.Result{Stdout: "RUNNING 0 0"}, nil
		case "durable-probe":
			if cmd.Args[3] != directory {
				return sandbox.Result{}, fmt.Errorf("probe used a different job directory: %s", cmd.Args[3])
			}
			if probes.Add(1) == 1 {
				close(probing)
				select {
				case <-release:
				case <-ctx.Done():
					return sandbox.Result{}, ctx.Err()
				}
				return sandbox.Result{Stdout: "RUNNING 0 0"}, nil
			}
			return sandbox.Result{Stdout: fmt.Sprintf("DONE 0 %d 0", len(output))}, nil
		case "durable-read":
			return sandbox.Result{Stdout: output}, nil
		default:
			return sandbox.Result{}, fmt.Errorf("unexpected durable command: %q", cmd.Args[2])
		}
	}}
	router, session := newPeekWorkspace(t, box)
	path := "/sessions/" + session.ID + "/workspace/"
	id := pendingID(t, perform(t, router, "alice", http.MethodGet, path+"changes", nil, http.StatusAccepted))
	waitPeekSignal(t, started)
	if probes.Load() != 0 {
		t.Fatal("the starter probed without a client peek")
	}

	first := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		for t.Context().Err() == nil {
			response := pollPeek(t.Context(), router, "alice", id)
			if probes.Load() > 0 || response.Code != http.StatusAccepted {
				first <- response
				return
			}
		}
	}()
	waitPeekSignal(t, probing)
	overlap := make(chan *httptest.ResponseRecorder, 1)
	go func() { overlap <- pollPeek(t.Context(), router, "alice", id) }()
	select {
	case response := <-overlap:
		if pendingID(t, response) != id || probes.Load() != 1 {
			t.Fatal("concurrent peek entered the in-flight probe")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("concurrent peek blocked on the in-flight probe")
	}
	close(release)
	if pendingID(t, <-first) != id {
		t.Fatal("running probe returned a different peek ID")
	}
	response := pollPeek(t.Context(), router, "alice", id)
	if response.Code != http.StatusOK {
		t.Fatalf("completed probe: %d %s", response.Code, response.Body)
	}
	changes := decode[workspaceChangesResponse](t, response)
	if changes.Branch != "main" || changes.Selection.Root != "src" || len(changes.Entries) != 1 ||
		changes.Entries[0].Path != "patch.txt" || changes.Additions != 2 || changes.Deletions != 1 {
		t.Fatalf("incorrect parsed changes: %+v", changes)
	}
	expectPeekMissing(t, pollPeek(t.Context(), router, "alice", id))
}

func newPeekWorkspace(t *testing.T, box sandbox.Workspace) (*gin.Engine, run.Session) {
	t.Helper()
	repo, _ := restFixture(t)
	provider := &workspaceProjectFixture{box: box}
	resolve := func(context.Context, string, string) (run.Target, error) { return run.Target{Provider: provider}, nil }
	service := run.NewService(repo.RunStores(), resolve, uuid.NewString, &run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
	session, err := service.CreateSession(t.Context(), "alice", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Projects.SetWorkspaceRoot(t.Context(), "alice", session.ID, "", "src"); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	config := DefaultConfig()
	config.Lifetime = t.Context()
	Register(router.Group(Prefix), service, fixtureApplication{}, slog.New(slog.DiscardHandler), config)
	return router, session
}

type peekWorkspaceFixture struct {
	sandbox.Workspace
	exec func(context.Context, sandbox.Command) (sandbox.Result, error)
}

func (w peekWorkspaceFixture) Exec(ctx context.Context, command sandbox.Command) (sandbox.Result, error) {
	return w.exec(ctx, command)
}

func (peekWorkspaceFixture) Close(context.Context) error { return nil }

func waitPeekSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("sandbox peek stage did not run")
	}
}

func TestSandboxPeekStoreLimitsAndExpiry(t *testing.T) {
	store := newSandboxPeekStore(t.Context())
	now := time.Now()
	var oldest string
	for range maxOwnerSandboxPeeks {
		id, entry := store.insert("alice")
		if entry == nil {
			t.Fatal("owner limit was reached early")
		}
		if oldest == "" {
			oldest = id
		}
	}
	if _, entry := store.insert("alice"); entry != nil {
		t.Fatal("owner exceeded the entry limit")
	}
	store.entries[oldest].expires = now
	if store.lookup(oldest, "alice").entry != nil {
		t.Fatal("lookup returned an expired entry")
	}
	for i := maxOwnerSandboxPeeks - 1; i < maxSandboxPeeks; i++ {
		if _, entry := store.insert(fmt.Sprint(i)); entry == nil {
			t.Fatal("instance limit was reached early")
		}
	}
	if _, entry := store.insert("bob"); entry != nil {
		t.Fatal("instance exceeded the entry limit")
	}
	for _, entry := range store.entries {
		entry.expires = now
	}
	id, entry := store.insert("bob")
	if entry == nil || len(store.entries) != 1 {
		t.Fatal("insert failed to prune expired entries")
	}
	store.finishWork(id, entry, peekResult{status: http.StatusOK}, nil)
	if untilExpiry := time.Until(entry.expires); untilExpiry <= 0 || untilExpiry > sandboxPeekResultTTL {
		t.Fatalf("invalid completed result expiry: %s", untilExpiry)
	}
}

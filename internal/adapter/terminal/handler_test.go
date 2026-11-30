package terminal_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/adapter/terminal"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

func TestTerminalStreamReplaysBeforeRunningAndJoinsInputOnShutdown(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	const owner, session = "owner", "session"
	db, err := sqlstore.Open(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	user := auth.User{ID: owner, Email: "owner@example.test"}
	if _, err := db.Accounts.OAuthUser(ctx, auth.Identity{Issuer: "https://fixture.example.test", Subject: user.ID, Email: user.Email}, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.Conversations.CreateSession(ctx, run.Session{ID: session, OwnerID: owner}); err != nil {
		t.Fatal(err)
	}

	allowInputReturn := make(chan struct{})
	releaseInput := sync.OnceFunc(func() { close(allowInputReturn) })
	defer releaseInput()
	shell := &streamFixtureShell{
		initialOutput: strings.NewReader("prompt> "),
		inputStarted:  make(chan struct{}),
		inputCanceled: make(chan struct{}),
		releaseInput:  allowInputReturn,
	}
	service := run.NewService(db.RunStores(), func(context.Context, string, string) (run.Target, error) {
		return run.Target{Provider: streamFixtureProvider{shell: shell}}, nil
	}, func() string { return "tab" }, &run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
	lifetime, shutdown := context.WithCancel(ctx)
	defer shutdown()
	tab, err := service.StartTerminal(ctx, lifetime, owner, session)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := service.Terminal(ctx, owner, session, tab.ID)
	if err != nil {
		t.Fatal(err)
	}
	for {
		_, n, _, changed := entry.Output(0, make([]byte, len("prompt> ")), nil)
		if n == len("prompt> ") {
			break
		}
		await(t, ctx, changed)
	}

	mux := http.NewServeMux()
	authenticated := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), user)))
		})
	}
	terminal.Routes(mux, lifetime, service, authenticated, func(h http.Handler) http.Handler { return h },
		func(*http.Request) (*auth.User, error) { return &user, nil }, slog.New(slog.DiscardHandler))
	streamServed := make(chan struct{})
	inputServed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/stream") {
			defer close(streamServed)
		} else if strings.HasSuffix(r.URL.Path, "/input") {
			defer close(inputServed)
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		server.URL+terminal.Path+"/stream?session="+session+"&terminal="+tab.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK ||
		!strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") ||
		resp.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("unexpected stream headers: status=%d header=%v", resp.StatusCode, resp.Header)
	}

	reader := bufio.NewReader(resp.Body)
	event, data, err := readSSE(reader)
	if err != nil || event != "output" {
		t.Fatalf("first event must be output: %q %q %v", event, data, err)
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil || string(raw) != "prompt> " {
		t.Fatalf("decoded replay = %q, err = %v", raw, err)
	}
	event, data, err = readSSE(reader)
	var state struct{ State run.TerminalState }
	if err != nil || event != "state" || json.Unmarshal([]byte(data), &state) != nil || state.State != run.TerminalRunning {
		t.Fatalf("running must follow replay: %q %q %v", event, data, err)
	}

	inputBody, _ := json.Marshal(map[string]string{
		"session":  session,
		"terminal": tab.ID,
		"data":     base64.StdEncoding.EncodeToString([]byte("input")),
	})
	inputDone := make(chan error, 1)
	go func() {
		inputReq, reqErr := http.NewRequestWithContext(ctx, http.MethodPost,
			server.URL+terminal.Path+"/input", bytes.NewReader(inputBody))
		if reqErr != nil {
			inputDone <- reqErr
			return
		}
		inputReq.Header.Set("Content-Type", "application/json")
		res, doErr := server.Client().Do(inputReq)
		if res != nil {
			_ = res.Body.Close()
		}
		inputDone <- doErr
	}()

	await(t, ctx, shell.inputStarted)
	shutdown()
	await(t, ctx, shell.inputCanceled)
	await(t, ctx, streamServed)
	select {
	case <-inputServed:
		t.Fatal("input handler returned while PTY input was still blocked")
	case <-time.After(20 * time.Millisecond):
	}
	releaseInput()
	await(t, ctx, inputServed)
	if err := <-inputDone; err != nil {
		t.Fatal(err)
	}
	if err := service.CloseTerminals(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestTerminalStreamSurvivesShortServerWriteTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const owner, session = "owner", "session"
	db, err := sqlstore.Open(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	user := auth.User{ID: owner, Email: "owner@example.test"}
	if _, err := db.Accounts.OAuthUser(ctx, auth.Identity{Issuer: "https://fixture.example.test", Subject: user.ID, Email: user.Email}, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.Conversations.CreateSession(ctx, run.Session{ID: session, OwnerID: owner}); err != nil {
		t.Fatal(err)
	}

	shell := &delayedOutputShell{delay: 180 * time.Millisecond, output: "after-timeout\n"}
	service := run.NewService(db.RunStores(), func(context.Context, string, string) (run.Target, error) {
		return run.Target{Provider: streamFixtureProvider{shell: shell}}, nil
	}, func() string { return "tab" }, &run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
	tab, err := service.StartTerminal(ctx, ctx, owner, session)
	if err != nil {
		t.Fatal(err)
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	authenticated := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), user)))
		})
	}
	terminal.Routes(httpserver.GinRoutes{IRoutes: router}, ctx, service, authenticated, func(h http.Handler) http.Handler { return h },
		func(*http.Request) (*auth.User, error) { return &user, nil }, slog.New(slog.DiscardHandler))
	server := httptest.NewUnstartedServer(httpserver.ServerTiming(router))
	server.Config.WriteTimeout = 80 * time.Millisecond
	server.Start()
	t.Cleanup(server.Close)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		server.URL+terminal.Path+"/stream?session="+session+"&terminal="+tab.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	reader := bufio.NewReader(resp.Body)
	for {
		event, data, err := readSSE(reader)
		if err != nil {
			t.Fatalf("stream failed under short WriteTimeout: %v", err)
		}
		if event != "output" {
			continue
		}
		decoded, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			t.Fatal(err)
		}
		if string(decoded) == "after-timeout\n" {
			break
		}
	}
	cancel()
	if err := service.CloseTerminals(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestTerminalInputAndResizeValidation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const owner, session = "owner", "session"
	db, err := sqlstore.Open(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	user := auth.User{ID: owner, Email: "owner@example.test"}
	if _, err := db.Accounts.OAuthUser(ctx, auth.Identity{Issuer: "https://fixture.example.test", Subject: user.ID, Email: user.Email}, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.Conversations.CreateSession(ctx, run.Session{ID: session, OwnerID: owner}); err != nil {
		t.Fatal(err)
	}
	shell := &delayedOutputShell{exitCh: make(chan struct{})}
	service := run.NewService(db.RunStores(), func(context.Context, string, string) (run.Target, error) {
		return run.Target{Provider: streamFixtureProvider{shell: shell}}, nil
	}, func() string { return "tab" }, &run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
	tab, err := service.StartTerminal(ctx, ctx, owner, session)
	if err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	authenticated := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), user)))
		})
	}
	terminal.Routes(mux, ctx, service, authenticated, func(h http.Handler) http.Handler { return h },
		func(*http.Request) (*auth.User, error) { return &user, nil }, slog.New(slog.DiscardHandler))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	streamReq, err := http.NewRequestWithContext(ctx, http.MethodGet,
		server.URL+terminal.Path+"/stream?session="+session+"&terminal="+tab.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	streamResp, err := server.Client().Do(streamReq)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = streamResp.Body.Close() }()
	reader := bufio.NewReader(streamResp.Body)
	for {
		event, data, readErr := readSSE(reader)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if event != "state" {
			continue
		}
		var state struct {
			State run.TerminalState `json:"state"`
		}
		if err := json.Unmarshal([]byte(data), &state); err != nil {
			t.Fatal(err)
		}
		if state.State == run.TerminalRunning {
			break
		}
		if state.State != run.TerminalStarting {
			t.Fatalf("unexpected state before running: %s", state.State)
		}
	}

	post := func(path string, payload any) int {
		body, _ := json.Marshal(payload)
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+terminal.Path+path, bytes.NewReader(body))
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, doErr := server.Client().Do(req)
		if doErr != nil {
			t.Fatal(doErr)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	if status := post("/input", map[string]string{"session": session, "terminal": tab.ID, "data": "!!invalid!!"}); status != http.StatusBadRequest {
		t.Fatalf("invalid base64 status = %d, want 400", status)
	}
	oversized := base64.StdEncoding.EncodeToString(make([]byte, sandbox.TerminalChunkSize+1))
	if status := post("/input", map[string]string{"session": session, "terminal": tab.ID, "data": oversized}); status != http.StatusBadRequest {
		t.Fatalf("oversized input status = %d, want 400", status)
	}
	if status := post("/input", map[string]string{
		"session": session, "terminal": tab.ID, "data": base64.StdEncoding.EncodeToString([]byte("ls\n")),
	}); status != http.StatusNoContent {
		t.Fatalf("valid input status = %d, want 204", status)
	}
	if status := post("/resize", map[string]any{"session": session, "terminal": tab.ID, "cols": 0, "rows": 24}); status != http.StatusBadRequest {
		t.Fatalf("invalid resize status = %d, want 400", status)
	}
	if status := post("/resize", map[string]any{"session": session, "terminal": tab.ID, "cols": 120, "rows": 40}); status != http.StatusNoContent {
		t.Fatalf("valid resize status = %d, want 204", status)
	}
	if !shell.resized || shell.size != (sandbox.TerminalSize{Cols: 120, Rows: 40}) {
		t.Fatalf("resize was not forwarded: resized=%t size=%+v", shell.resized, shell.size)
	}

	close(shell.exitCh)
	for {
		event, data, readErr := readSSE(reader)
		if readErr != nil {
			t.Fatalf("expected exited state before EOF: %v", readErr)
		}
		if event == "state" && data == `{"state":"exited"}` {
			break
		}
	}
	if _, _, readErr := readSSE(reader); !errors.Is(readErr, io.EOF) {
		t.Fatalf("after exited state got err = %v, want io.EOF", readErr)
	}
	cancel()
	if err := service.CloseTerminals(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestTerminalRoutesEnforceAuthAndJSON(t *testing.T) {
	ctx := t.Context()
	mux := http.NewServeMux()
	requireUser := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Test-User") == "" {
				http.Error(w, "Sign-in required.", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: r.Header.Get("X-Test-User")})))
		})
	}
	sameOriginJSON := func(next http.Handler) http.Handler {
		protected := http.NewCrossOriginProtection().Handler(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || contentType != "application/json" {
				http.Error(w, "An application/json body is required.", http.StatusUnsupportedMediaType)
				return
			}
			protected.ServeHTTP(w, r)
		})
	}
	terminal.Routes(mux, ctx, nil, requireUser, sameOriginJSON,
		func(*http.Request) (*auth.User, error) { return nil, nil }, slog.New(slog.DiscardHandler))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+terminal.Path+"/stream?session=s1&terminal=t1", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /stream = %d, want 401", resp.StatusCode)
	}

	for _, endpoint := range []string{"/input", "/resize"} {
		postReq, postErr := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+terminal.Path+endpoint, strings.NewReader(`{}`))
		if postErr != nil {
			t.Fatal(postErr)
		}
		postReq.Header.Set("X-Test-User", "owner")
		postReq.Header.Set("Content-Type", "text/plain")
		postResp, doErr := server.Client().Do(postReq)
		if doErr != nil {
			t.Fatal(doErr)
		}
		_ = postResp.Body.Close()
		if postResp.StatusCode != http.StatusUnsupportedMediaType {
			t.Fatalf("non-JSON POST %s = %d, want 415", endpoint, postResp.StatusCode)
		}

		unauthReq, unauthErr := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+terminal.Path+endpoint, strings.NewReader(`{}`))
		if unauthErr != nil {
			t.Fatal(unauthErr)
		}
		unauthReq.Header.Set("Content-Type", "application/json")
		unauthResp, doErr := server.Client().Do(unauthReq)
		if doErr != nil {
			t.Fatal(doErr)
		}
		_ = unauthResp.Body.Close()
		if unauthResp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthenticated POST %s = %d, want 401", endpoint, unauthResp.StatusCode)
		}
	}
}

func readSSE(reader *bufio.Reader) (event, data string, err error) {
	var lines []string
	for {
		line, readErr := reader.ReadString('\n')
		if readErr != nil {
			return "", "", readErr
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if event != "" || len(lines) != 0 {
				return event, strings.Join(lines, "\n"), nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if value, ok := strings.CutPrefix(line, "event:"); ok {
			event = strings.TrimSpace(value)
		} else if value, ok := strings.CutPrefix(line, "data:"); ok {
			lines = append(lines, strings.TrimSpace(value))
		}
	}
}

func await(t *testing.T, ctx context.Context, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

type streamFixtureProvider struct {
	sandbox.ProjectProvider
	shell sandbox.Terminal
}

func (p streamFixtureProvider) Acquire(context.Context, sandbox.Spec) (sandbox.Workspace, error) {
	return streamFixtureWorkspace{shell: p.shell}, nil
}

type streamFixtureWorkspace struct {
	sandbox.Workspace
	shell sandbox.Terminal
}

func (w streamFixtureWorkspace) OpenTerminal(ctx context.Context, _ sandbox.TerminalSize) (sandbox.Terminal, error) {
	switch shell := w.shell.(type) {
	case *streamFixtureShell:
		shell.lifetime = ctx
	case *delayedOutputShell:
		shell.lifetime = ctx
	}
	return w.shell, nil
}

func (streamFixtureWorkspace) Close(context.Context) error { return nil }

type streamFixtureShell struct {
	sandbox.Terminal
	lifetime      context.Context
	initialOutput *strings.Reader
	inputStarted  chan struct{}
	inputCanceled chan struct{}
	releaseInput  <-chan struct{}
}

func (s *streamFixtureShell) Read(buf []byte) (int, error) {
	if s.initialOutput.Len() != 0 {
		return s.initialOutput.Read(buf)
	}
	<-s.lifetime.Done()
	return 0, s.lifetime.Err()
}

func (s *streamFixtureShell) Input(ctx context.Context, _ []byte) error {
	close(s.inputStarted)
	<-ctx.Done()
	close(s.inputCanceled)
	<-s.releaseInput
	return ctx.Err()
}

func (*streamFixtureShell) Close(context.Context) error { return nil }

type delayedOutputShell struct {
	sandbox.Terminal
	lifetime context.Context
	delay    time.Duration
	output   string
	emitted  bool
	exitCh   chan struct{}
	resized  bool
	size     sandbox.TerminalSize
}

func (s *delayedOutputShell) Read(buf []byte) (int, error) {
	if !s.emitted && s.output != "" {
		s.emitted = true
		if s.delay > 0 {
			timer := time.NewTimer(s.delay)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-s.lifetime.Done():
				return 0, s.lifetime.Err()
			}
		}
		n := copy(buf, s.output)
		return n, nil
	}
	if s.emitted || s.output == "" {
		select {
		case <-s.exitCh:
			return 0, io.EOF
		case <-s.lifetime.Done():
			return 0, s.lifetime.Err()
		}
	}
	return 0, io.EOF
}

func (*delayedOutputShell) Input(context.Context, []byte) error { return nil }

func (s *delayedOutputShell) Resize(_ context.Context, size sandbox.TerminalSize) error {
	s.resized = true
	s.size = size
	return nil
}

func (*delayedOutputShell) Close(context.Context) error { return nil }

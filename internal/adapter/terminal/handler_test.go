package terminal_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/adapter/terminal"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

const terminalQuery = "?session=session&terminal=tab"

func TestTerminalRoutes(t *testing.T) {
	zero, last := uint64(0), ^uint64(0)
	for _, tc := range []struct {
		name, path, body string
		phase, response  string
		status           int
		operation        string
		size             sandbox.TerminalSize
		offset           *uint64
		data             string
		output           run.TerminalPollResult
		noStore          bool
		deadline         bool
	}{
		{name: "list", path: "?session=session", phase: "terminal_list", status: 200, operation: "list",
			response: `[{"id":"tab","number":2}]`},
		{name: "poll", path: "/poll" + terminalQuery + "&offset=18446744073709551615", phase: "terminal_poll",
			status: 200, operation: "poll", offset: &last, noStore: true, deadline: true,
			output:   run.TerminalPollResult{State: run.TerminalRunning, Offset: 14, Data: []byte{0, 255}, More: true, Truncated: true},
			response: `{"state":"running","offset":14,"data":"AP8=","more":true,"truncated":true}`},
		{name: "poll without offset", path: "/poll" + terminalQuery, phase: "terminal_poll",
			status: 200, operation: "poll", offset: &zero, noStore: true, deadline: true,
			output: run.TerminalPollResult{State: run.TerminalExited, Offset: 4}, response: `{"state":"exited","offset":4}`},
		{name: "create with default size", path: "/create", body: `{"session":"session"}`, phase: "terminal_register",
			status: 201, operation: "create", size: sandbox.TerminalSize{Cols: 80, Rows: 24}, response: `{"id":"tab","number":2}`},
		{name: "create with size", path: "/create", body: `{"session":"session","cols":100,"rows":35}`, phase: "terminal_register",
			status: 201, operation: "create", size: sandbox.TerminalSize{Cols: 100, Rows: 35}, response: `{"id":"tab","number":2}`},
		{name: "input with offset", path: "/input", body: `{"session":"session","terminal":"tab","data":"AP8=","offset":0}`,
			phase: "pty_input", status: 200, operation: "input", offset: &zero, data: "\x00\xff", noStore: true, deadline: true,
			output:   run.TerminalPollResult{State: run.TerminalRunning, Offset: 2, Data: []byte("ok")},
			response: `{"state":"running","offset":2,"data":"b2s="}`},
		{name: "input without offset", path: "/input", body: `{"session":"session","terminal":"tab","data":"eAo="}`,
			phase: "pty_input", status: 204, operation: "input", data: "x\n", deadline: true},
		{name: "resize", path: "/resize", body: `{"session":"session","terminal":"tab","cols":100,"rows":35}`,
			phase: "pty_resize", status: 204, operation: "resize", size: sandbox.TerminalSize{Cols: 100, Rows: 35}, deadline: true},
		{name: "close", path: "/close", body: `{"session":"session","terminal":"tab"}`, phase: "terminal_close",
			status: 204, operation: "close", deadline: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := &terminalSource{output: tc.output}
			handler := terminalRouter(source)
			method := http.MethodGet
			if tc.body != "" {
				method = http.MethodPost
			}
			out := httptest.NewRecorder()
			handler.ServeHTTP(out, terminalRequest(method, tc.path, tc.body))
			if out.Code != tc.status || strings.TrimSpace(out.Body.String()) != tc.response {
				t.Fatalf("response = %d %q, want %d %q", out.Code, out.Body, tc.status, tc.response)
			}
			if tc.response != "" && out.Header().Get("Content-Type") != "application/json" {
				t.Fatalf("Content-Type = %q", out.Header().Get("Content-Type"))
			}
			if tc.noStore && out.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("Cache-Control = %q", out.Header().Get("Cache-Control"))
			}
			if got := strings.Join(out.Header().Values("Server-Timing"), ", "); !strings.Contains(got, tc.phase+";dur=") {
				t.Fatalf("Server-Timing = %q, want %q phase", got, tc.phase)
			}
			want := terminalCall{
				operation: tc.operation, owner: "owner", session: "session",
				offset: tc.offset, data: tc.data, size: tc.size, deadline: tc.deadline,
			}
			if tc.operation != "list" && tc.operation != "create" {
				want.tab = "tab"
			}
			if !reflect.DeepEqual(source.call, want) || source.calls != 1 {
				t.Fatalf("call count = %d, call = %+v, want %+v", source.calls, source.call, want)
			}
		})
	}
}

func TestTerminalRoutesAuthenticateEveryRequest(t *testing.T) {
	handler := terminalRouter(nil)
	for _, path := range []string{"?session=session", "/poll" + terminalQuery, "/create", "/close", "/input", "/resize"} {
		method := http.MethodPost
		if strings.Contains(path, "?") {
			method = http.MethodGet
		}
		t.Run(path, func(t *testing.T) {
			req := terminalRequest(method, path, "{}")
			req.Header.Del("X-Test-User")
			out := httptest.NewRecorder()
			handler.ServeHTTP(out, req)
			if out.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", out.Code)
			}
		})
	}
}

func TestTerminalWritesRequireSameOriginJSON(t *testing.T) {
	handler := terminalRouter(nil)
	for _, path := range []string{"/create", "/close", "/input", "/resize"} {
		t.Run(path, func(t *testing.T) {
			req := terminalRequest(http.MethodPost, path, "{}")
			req.Header.Set("Origin", "https://other.example.test")
			out := httptest.NewRecorder()
			handler.ServeHTTP(out, req)
			if out.Code != http.StatusForbidden {
				t.Fatalf("cross-origin status = %d, want 403", out.Code)
			}
			req = terminalRequest(http.MethodPost, path, "{}")
			req.Header.Set("Content-Type", "text/plain")
			out = httptest.NewRecorder()
			handler.ServeHTTP(out, req)
			if out.Code != http.StatusUnsupportedMediaType {
				t.Fatalf("non-JSON status = %d, want 415", out.Code)
			}
		})
	}
}

func TestTerminalRoutesRejectInvalidRequests(t *testing.T) {
	oversized := base64.StdEncoding.EncodeToString(make([]byte, sandbox.TerminalChunkSize+1))
	for _, tc := range []struct{ name, path, body string }{
		{name: "missing session", path: "?session="},
		{name: "long session", path: "?session=" + strings.Repeat("x", 129)},
		{name: "invalid session characters", path: "?session=bad%2Fsession"},
		{name: "missing terminal", path: "/poll?session=session"},
		{name: "dot terminal", path: "/poll?session=session&terminal=.."},
		{name: "invalid offset", path: "/poll" + terminalQuery + "&offset=abc"},
		{name: "empty offset", path: "/poll" + terminalQuery + "&offset="},
		{name: "invalid URL offset", path: "/poll" + terminalQuery + "&offset=%xx"},
		{name: "negative offset", path: "/poll" + terminalQuery + "&offset=-1"},
		{name: "overflowing offset", path: "/poll" + terminalQuery + "&offset=18446744073709551616"},
		{name: "create missing session", path: "/create", body: `{}`},
		{name: "create partial size", path: "/create", body: `{"session":"session","cols":80}`},
		{name: "create oversized", path: "/create", body: `{"session":"session","cols":501,"rows":24}`},
		{name: "close missing terminal", path: "/close", body: `{"session":"session"}`},
		{name: "empty input", path: "/input", body: `{"session":"session","terminal":"tab","data":""}`},
		{name: "bad base64", path: "/input", body: `{"session":"session","terminal":"tab","data":"!!"}`},
		{name: "large input", path: "/input", body: `{"session":"session","terminal":"tab","data":"` + oversized + `"}`},
		{name: "negative input offset", path: "/input", body: `{"session":"session","terminal":"tab","data":"eA==","offset":-1}`},
		{name: "resize missing size", path: "/resize", body: `{"session":"session","terminal":"tab"}`},
		{name: "resize invalid size", path: "/resize", body: `{"session":"session","terminal":"tab","cols":80,"rows":1}`},
		{name: "resize invalid terminal", path: "/resize", body: `{"session":"session","terminal":"a b","cols":80,"rows":24}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := terminalRouter(nil)
			method := http.MethodGet
			if tc.body != "" {
				method = http.MethodPost
			}
			out := httptest.NewRecorder()
			handler.ServeHTTP(out, terminalRequest(method, tc.path, tc.body))
			assertTerminalError(t, out, 400, "INVALID_TERMINAL_REQUEST")
		})
	}
}

func TestTerminalErrorResponses(t *testing.T) {
	unknown := errors.New("private upstream error")
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{run.ErrSession, 404, "TERMINAL_NOT_FOUND"},
		{run.ErrTerminalNotFound, 404, "TERMINAL_NOT_FOUND"},
		{run.ErrTerminalLimit, 409, "TERMINAL_LIMIT"},
		{run.ErrWorkspaceBusy, 409, "WORKSPACE_BUSY"},
		{run.ErrTerminalUnavailable, 503, "TERMINAL_UNAVAILABLE"},
		{unknown, 500, "TERMINAL_UNAVAILABLE"},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			handler := terminalRouter(&terminalSource{err: fmt.Errorf("terminal operation: %w", tc.err)})
			out := httptest.NewRecorder()
			handler.ServeHTTP(out, terminalRequest(http.MethodGet, "/poll"+terminalQuery, ""))
			assertTerminalError(t, out, tc.status, tc.code)
			if strings.Contains(out.Body.String(), unknown.Error()) {
				t.Fatal("response contains a private upstream error")
			}
		})
	}
	handler := terminalRouter(&terminalSource{err: run.ErrTerminalNotFound})
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, terminalRequest(http.MethodPost, "/close", `{"session":"session","terminal":"tab"}`))
	if out.Code != http.StatusNoContent || out.Body.Len() != 0 {
		t.Fatalf("close missing terminal = %d %q", out.Code, out.Body)
	}
}

func assertTerminalError(t *testing.T, out *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if out.Code != status || out.Header().Get("X-Shinona-Error-Code") != code ||
		!strings.Contains(out.Body.String(), `"code":"`+code+`"`) {
		t.Fatalf("response = %d %q, want %d %q", out.Code, out.Body, status, code)
	}
}

func terminalRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, "https://app.example.test"+terminal.Path+path, strings.NewReader(body))
	req.Header.Set("X-Test-User", "owner")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://app.example.test")
	return req
}

func terminalRouter(source terminal.Source) http.Handler {
	requireUser := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			owner := r.Header.Get("X-Test-User")
			if owner == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			httpserver.AllowBusinessTiming(w)
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: owner})))
		})
	}
	sameOriginJSON := func(next http.Handler) http.Handler {
		protected := http.NewCrossOriginProtection().Handler(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mediaType != "application/json" {
				w.WriteHeader(http.StatusUnsupportedMediaType)
				return
			}
			protected.ServeHTTP(w, r)
		})
	}
	mux := http.NewServeMux()
	terminal.Routes(mux, source, requireUser, sameOriginJSON, slog.New(slog.DiscardHandler))
	return httpserver.AuthenticatedServerTiming(mux)
}

type terminalCall struct {
	operation, owner, session, tab string
	size                           sandbox.TerminalSize
	data                           string
	offset                         *uint64
	deadline                       bool
}

type terminalSource struct {
	err    error
	output run.TerminalPollResult
	call   terminalCall
	calls  int
}

func (s *terminalSource) record(ctx context.Context, call terminalCall) {
	deadline, ok := ctx.Deadline()
	call.deadline = ok && time.Until(deadline) <= 10*time.Second
	s.call = call
	s.calls++
}

func (s *terminalSource) Terminals(ctx context.Context, owner, session string) ([]run.TerminalTab, error) {
	s.record(ctx, terminalCall{operation: "list", owner: owner, session: session})
	return []run.TerminalTab{{ID: "tab", Number: 2}}, s.err
}

func (s *terminalSource) StartTerminal(ctx context.Context, owner, session string, size sandbox.TerminalSize) (run.TerminalTab, error) {
	s.record(ctx, terminalCall{operation: "create", owner: owner, session: session, size: size})
	return run.TerminalTab{ID: "tab", Number: 2}, s.err
}

func (s *terminalSource) PollTerminal(ctx context.Context, owner, session, tab string, offset uint64) (run.TerminalPollResult, error) {
	s.record(ctx, terminalCall{operation: "poll", owner: owner, session: session, tab: tab, offset: &offset})
	return s.output, s.err
}

func (s *terminalSource) TerminalInput(ctx context.Context, owner, session, tab string, data []byte, offset *uint64,
) (run.TerminalPollResult, error) {
	s.record(ctx, terminalCall{operation: "input", owner: owner, session: session, tab: tab, data: string(data), offset: offset})
	return s.output, s.err
}

func (s *terminalSource) ResizeTerminal(ctx context.Context, owner, session, tab string, size sandbox.TerminalSize) error {
	s.record(ctx, terminalCall{operation: "resize", owner: owner, session: session, tab: tab, size: size})
	return s.err
}

func (s *terminalSource) StopTerminal(ctx context.Context, owner, session, tab string) error {
	s.record(ctx, terminalCall{operation: "close", owner: owner, session: session, tab: tab})
	return s.err
}

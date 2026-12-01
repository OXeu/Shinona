package sandbox

import (
	"context"
	"encoding/base64"
	"errors"
	"math"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTerminalSize(t *testing.T) {
	for _, test := range []struct {
		size, want TerminalSize
		valid      bool
	}{
		{size: TerminalSize{}, want: TerminalSize{Cols: 80, Rows: 24}, valid: true},
		{size: TerminalSize{Cols: 2, Rows: 2}, want: TerminalSize{Cols: 2, Rows: 2}, valid: true},
		{size: TerminalSize{Cols: 500, Rows: 300}, want: TerminalSize{Cols: 500, Rows: 300}, valid: true},
		{size: TerminalSize{Cols: 501, Rows: 300}, want: TerminalSize{Cols: 501, Rows: 300}},
		{size: TerminalSize{Cols: 2, Rows: 301}, want: TerminalSize{Cols: 2, Rows: 301}},
		{size: TerminalSize{Cols: 80}, want: TerminalSize{Cols: 80}},
	} {
		got, valid := test.size.DefaultOrValid()
		if got != test.want || valid != test.valid {
			t.Errorf("%+v.DefaultOrValid() = %+v, %v, want %+v, %v", test.size, got, valid, test.want, test.valid)
		}
	}
}

func TestSandboxTerminalValidatesBeforeExec(t *testing.T) {
	ctx := t.Context()
	for _, id := range []string{"", ".", "..", "a/b", "é", "line\n", strings.Repeat("a", 129)} {
		_, createErr := CreateSandboxTerminal(ctx, nil, TerminalCreateOptions{ID: id, Session: "session"})
		_, listErr := ListSandboxTerminals(ctx, nil, id)
		_, pollErr := PollSandboxTerminal(ctx, nil, "session", id, 0, 0)
		_, inputErr := InputSandboxTerminal(ctx, nil, id, "terminal", nil, nil, 0, 0)
		resizeErr := ResizeSandboxTerminal(ctx, nil, "session", id, TerminalSize{Cols: 80, Rows: 24})
		closeErr := CloseSandboxTerminal(ctx, nil, "session", id)
		if slices.Contains([]error{createErr, listErr, pollErr, inputErr, resizeErr, closeErr}, nil) {
			t.Fatalf("invalid ID %q was accepted", id)
		}
	}
	if _, err := InputSandboxTerminal(ctx, nil, "s", "t", make([]byte, TerminalChunkSize+1), nil, 0, 0); err == nil {
		t.Fatal("oversized input was accepted")
	}
	if err := ResizeSandboxTerminal(ctx, nil, "s", "t", TerminalSize{}); err == nil {
		t.Fatal("resize accepted an empty size")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := CloseAllSandboxTerminals(canceled, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("close with canceled context returned %v", err)
	}
}

func TestCreateSandboxTerminal(t *testing.T) {
	const session, id = "session", ".lock"
	ws := durableMockWorkspace{exec: func(_ context.Context, cmd Command) (Result, error) {
		checkTerminalCommand(t, cmd, "terminal-create", terminalCreateScript,
			session, id, "80", "24", "8", "32", terminalPythonWorker, terminalScriptWorker)
		return Result{Stdout: "OK\n.lock 3 running\n"}, nil
	}}
	info, err := CreateSandboxTerminal(t.Context(), ws, TerminalCreateOptions{Session: session, ID: id})
	want := TerminalInfo{ID: id, Session: session, Number: 3, State: TerminalRunning}
	if err != nil || info != want {
		t.Fatalf("create = %+v, %v, want %+v", info, err, want)
	}
}

func TestTerminalFallbackLaunchPreservesShellUmask(t *testing.T) {
	fallback := regexp.MustCompile(`(?m)^\s*\(trap '' HUP; exec ([^\n]*)\) </dev/null`)
	launch := fallback.FindStringSubmatch(terminalCreateScript)
	if len(launch) == 0 {
		t.Fatal("terminal create script has no hangup-ignoring fallback launcher")
	}
	const want = `"$@" "$workdir" "$cols" "$rows" "$shell_umask"`
	if launch[1] != want {
		t.Fatalf("terminal fallback exec arguments = %s, want %s", launch[1], want)
	}
}

func TestPollSandboxTerminal(t *testing.T) {
	ws := durableMockWorkspace{exec: func(_ context.Context, cmd Command) (Result, error) {
		checkTerminalCommand(t, cmd, "terminal-poll", terminalPollScript, "s", "t", "18446744073709551615", "32768", "0")
		return Result{Stdout: "OK running 262147 1 1\nAP+A\n"}, nil
	}}
	got, err := PollSandboxTerminal(t.Context(), ws, "s", "t", math.MaxUint64, TerminalPollChunkSize+1)
	if err != nil || got.State != TerminalRunning || got.Offset != 262147 || !got.More || !got.Truncated ||
		!slices.Equal(got.Data, []byte{0, 255, 128}) {
		t.Fatalf("poll = %+v, %v", got, err)
	}
}

func TestInputSandboxTerminal(t *testing.T) {
	data := []byte{0, '\n', 255}
	payload := base64.StdEncoding.EncodeToString(data)
	cursor := uint64(34)
	for _, test := range []struct {
		offset         *uint64
		arg, out, wait string
		state          TerminalState
		delay          time.Duration
	}{
		{out: "OK\n", wait: "0", delay: -time.Second},
		{offset: &cursor, arg: "34", out: "OK exited 37 0 0\nAAr/\n", wait: "200", state: TerminalExited, delay: time.Second},
	} {
		calls := 0
		ws := durableMockWorkspace{exec: func(_ context.Context, cmd Command) (Result, error) {
			calls++
			checkTerminalCommand(t, cmd, "terminal-input", terminalInputScript, "s", "t", test.arg, "64", test.wait, payload)
			return Result{Stdout: test.out}, nil
		}}
		got, err := InputSandboxTerminal(t.Context(), ws, "s", "t", data, test.offset, test.delay, 64)
		if err != nil || got.State != test.state || calls != 1 {
			t.Fatalf("input = %+v, %v after %d calls", got, err, calls)
		}
		if test.offset != nil && (got.Offset != 37 || !slices.Equal(got.Data, data)) {
			t.Fatalf("input poll returned %+v", got)
		}
	}
}

func TestListSandboxTerminals(t *testing.T) {
	for _, test := range []struct {
		out  string
		want []TerminalInfo
	}{
		{out: "OK\n", want: []TerminalInfo{}},
		{out: "OK\nlast 9 running\nfirst 2 starting\n", want: []TerminalInfo{
			{ID: "first", Session: "s", Number: 2, State: TerminalStarting},
			{ID: "last", Session: "s", Number: 9, State: TerminalRunning},
		}},
	} {
		ws := durableMockWorkspace{exec: func(_ context.Context, cmd Command) (Result, error) {
			checkTerminalCommand(t, cmd, "terminal-list", terminalListScript, "s")
			return Result{Stdout: test.out}, nil
		}}
		got, err := ListSandboxTerminals(t.Context(), ws, "s")
		if err != nil || got == nil || !slices.Equal(got, test.want) {
			t.Fatalf("list = %+v, %v, want %+v", got, err, test.want)
		}
	}
}

func TestSandboxTerminalLifecycleCommands(t *testing.T) {
	ctx := t.Context()
	size := TerminalSize{Cols: 111, Rows: 35}
	for _, test := range []struct {
		name, script string
		args         []string
		call         func(Workspace) error
	}{
		{"terminal-resize", terminalResizeScript, []string{"s", "t", "111", "35"}, func(ws Workspace) error {
			return ResizeSandboxTerminal(ctx, ws, "s", "t", size)
		}},
		{"terminal-close", terminalCloseScript, []string{"s", "t"}, func(ws Workspace) error {
			return CloseSandboxTerminal(ctx, ws, "s", "t")
		}},
		{"terminal-close-session", terminalCloseManyScript, []string{"s"}, func(ws Workspace) error {
			return CloseSessionTerminals(ctx, ws, "s")
		}},
		{"terminal-close-all", terminalCloseManyScript, []string{""}, func(ws Workspace) error {
			return CloseAllSandboxTerminals(ctx, ws)
		}},
	} {
		ws := durableMockWorkspace{exec: func(_ context.Context, cmd Command) (Result, error) {
			checkTerminalCommand(t, cmd, test.name, test.script, test.args...)
			return Result{Stdout: "OK\n"}, nil
		}}
		if err := test.call(ws); err != nil {
			t.Errorf("%s returned %v", test.name, err)
		}
	}
}

func TestSandboxTerminalProtocolErrors(t *testing.T) {
	for _, test := range []struct {
		result Result
		want   error
	}{
		{Result{Stdout: "NOT_FOUND\n"}, ErrTerminalNotFound},
		{Result{Stdout: "LIMIT\n"}, ErrTerminalLimit},
		{Result{Stdout: "UNAVAILABLE\n"}, ErrTerminalUnavailable},
		{Result{Stdout: "OK unknown 0 0 0\n\n"}, errTerminalProtocol},
		{Result{Stdout: "OK exited -1 0 0\n\n"}, errTerminalProtocol},
		{Result{Stdout: "OK exited 3 2 0\nYWJj\n"}, errTerminalProtocol},
		{Result{Stdout: "OK exited 3 0 0\n??\n"}, errTerminalProtocol},
		{Result{Stdout: "OK exited 3 0 0\nYWJj\n"}, errTerminalProtocol},
		{Result{Stdout: "OK exited 0 0 0\n\n", Truncated: true}, errTerminalProtocol},
	} {
		ws := durableMockWorkspace{exec: func(context.Context, Command) (Result, error) { return test.result, nil }}
		if _, err := PollSandboxTerminal(t.Context(), ws, "s", "t", 0, 2); !errors.Is(err, test.want) {
			t.Errorf("poll of %q returned %v, want %v", test.result.Stdout, err, test.want)
		}
	}
}

func checkTerminalCommand(t *testing.T, cmd Command, name, script string, args ...string) {
	t.Helper()
	prefix := []string{"-c", script, name, defaultTerminalHostRoot}
	if cmd.Program != "sh" || cmd.StdoutLimit != MaxFileBytes || !slices.Equal(cmd.Args, append(prefix, args...)) {
		t.Fatalf("unexpected command for %s", name)
	}
}

package pigo

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sky-valley/pi/agent"
	"github.com/sky-valley/pi/ai"

	"github.com/OXeu/shinona/internal/adapter/mcp"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/settings"
)

// The fixture models sandbox files in memory; no shell runs on the host.
type outputWorkspace struct {
	sandbox.Workspace
	t              *testing.T
	files          map[string]string
	calls, chunks  int
	fail           bool
	noGzip         bool
	gzipFail       bool
	gzipAppendFail bool
	failAt         int
	cancelAt       int
	cancel         context.CancelFunc
	scripts        []string
	command        sandbox.Command
	result         sandbox.Result
}

func (w *outputWorkspace) Exec(_ context.Context, command sandbox.Command) (sandbox.Result, error) {
	w.t.Helper()
	w.calls++
	args := command.Args
	if command.Program != "sh" || len(args) < 4 || args[0] != "-c" || args[2] != "sh" {
		w.t.Fatalf("unexpected spill command: %+v", command)
	}
	w.scripts = append(w.scripts, args[1])
	if w.fail || w.calls == w.failAt {
		return sandbox.Result{}, errors.New("sandbox write failed")
	}
	if w.calls == w.cancelAt {
		w.cancel()
		return sandbox.Result{ExitCode: 1}, nil
	}
	if w.files == nil {
		w.files = make(map[string]string)
	}
	wantArgs := 5
	switch args[1] {
	case finishGzipToolOutputScript:
		wantArgs = 6
	case cleanupGzipToolOutputScript:
		wantArgs = 4
	}
	if len(args) != wantArgs {
		w.t.Fatalf("unexpected spill arguments: %v", args)
	}
	switch args[1] {
	case startToolOutputScript, startGzipToolOutputScript:
		suffix := ".txt.tmp"
		if args[1] == startGzipToolOutputScript {
			suffix = ".txt.gz.tmp"
			if w.noGzip {
				return sandbox.Result{ExitCode: 1}, nil
			}
		}
		if args[3] != toolOutputRoot || path.Dir(args[4]) != toolOutputRoot || !strings.HasSuffix(args[4], suffix) {
			w.t.Fatalf("invalid spill destination: %v", args[3:])
		}
		if args[1] == startToolOutputScript {
			if _, exists := w.files[strings.TrimSuffix(args[4], ".tmp")+".gz.tmp"]; exists {
				w.t.Fatal("raw transfer started before gzip staging cleanup")
			}
		}
		if _, exists := w.files[args[4]]; exists {
			w.t.Fatal("temporary name reused")
		}
		w.files[args[4]] = ""
	case appendToolOutputScript:
		if _, exists := w.files[args[3]]; !exists || len(args[4]) > 64<<10 {
			w.t.Fatal("invalid spill append")
		}
		chunk, err := base64.StdEncoding.DecodeString(args[4])
		if err != nil || len(chunk) > toolOutputChunkBytes {
			w.t.Fatalf("invalid encoded chunk: %v", err)
		}
		w.files[args[3]] += string(chunk)
		w.chunks++
		if w.gzipAppendFail && strings.HasSuffix(args[3], ".gz.tmp") {
			return sandbox.Result{ExitCode: 1}, nil
		}
	case finishToolOutputScript:
		data, exists := w.files[args[3]]
		if !exists || args[3] != args[4]+".tmp" {
			w.t.Fatal("spill did not atomically publish its temporary file")
		}
		w.files[args[4]] = data
		delete(w.files, args[3])
	case finishGzipToolOutputScript:
		return w.finishGzipOutput(args[3], args[4], args[5]), nil
	case cleanupGzipToolOutputScript:
		if path.Dir(args[3]) != toolOutputRoot || !strings.HasSuffix(args[3], ".txt.gz.tmp") {
			w.t.Fatalf("invalid gzip cleanup destination: %q", args[3])
		}
		delete(w.files, args[3])
	default:
		w.t.Fatalf("unexpected spill script: %q", args[1])
	}
	return sandbox.Result{}, nil
}

func (w *outputWorkspace) ReadFile(_ context.Context, filename string) ([]byte, error) {
	return []byte(w.files[filename]), nil
}

func (w *outputWorkspace) ExecDurable(_ context.Context, _ string, command sandbox.Command,
	_ sandbox.DurableExecOptions,
) (sandbox.Result, error) {
	w.command = command
	return w.result, nil
}

func assertSpilledOutput(t *testing.T, workspace *outputWorkspace, output, prefix, full string) string {
	t.Helper()
	gotPrefix, notice, found := strings.Cut(output, outputNotice)
	if !found || gotPrefix != prefix || !utf8.ValidString(output) || !strings.Contains(notice, fmt.Sprintf("%d bytes", len(full))) {
		t.Fatalf("incorrect prefix or byte count: prefix bytes=%d, notice=%q", len(gotPrefix), notice)
	}
	_, filename, found := strings.Cut(notice, toolOutputRoot+"/")
	filename = toolOutputRoot + "/" + filename
	if !found || path.Dir(filename) != toolOutputRoot || !strings.HasSuffix(filename, ".txt") {
		t.Fatalf("missing final sandbox file path: %q", notice)
	}
	if content, ok := workspace.files[filename]; !ok || content != full {
		t.Fatalf("spill has %d bytes, want %d, present=%v", len(content), len(full), ok)
	}
	return filename
}

func TestToolOutputWithinLimitDoesNotSpill(t *testing.T) {
	workspace := &outputWorkspace{t: t}
	for _, value := range []string{"", "abc", "界a"} {
		if got := overflowToolText(t.Context(), workspace, value, 4); got != value || workspace.calls != 0 {
			t.Fatalf("small output changed: %q, calls=%d", got, workspace.calls)
		}
	}
}

func TestToolOutputSpillPreservesUTF8AndFullContent(t *testing.T) {
	for _, tc := range []struct {
		name, text, prefix string
		limit              int
	}{
		{"ascii", "abcdef", "abcd", 4},
		{"split rune", "ab界c", "ab", 4},
		{"exact rune", "ab界c", "ab界", 5},
		{"replacement rune", "a\xffbc", "a�", 4},
		{"large chunks", strings.Repeat("界\x00'\n", 24000), strings.Repeat("界\x00'\n", 100), 600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := &outputWorkspace{t: t}
			output := overflowToolText(t.Context(), workspace, tc.text, tc.limit)
			full := strings.ToValidUTF8(tc.text, "�")
			assertSpilledOutput(t, workspace, output, tc.prefix, full)
			// All these cases fit in one chunk after optional compression.
			wantChunks := 1
			if workspace.chunks != wantChunks || len(workspace.files) != 1 || workspace.calls != wantChunks+2 {
				t.Fatalf("spill calls=%d chunks=%d files=%d", workspace.calls, workspace.chunks, len(workspace.files))
			}
		})
	}
}

func TestToolOutputSpillFailureKeepsPrefix(t *testing.T) {
	for _, name := range []string{"no workspace", "write failure", "canceled"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			var workspace sandbox.Workspace
			switch name {
			case "write failure":
				workspace = &outputWorkspace{t: t, fail: true}
			case "canceled":
				ws := &outputWorkspace{t: t}
				workspace = ws
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
				defer func() {
					if ws.calls != 0 {
						t.Fatal("canceled spill invoked the workspace")
					}
				}()
			}
			got := overflowToolText(ctx, workspace, "ab界c", 4)
			if !strings.HasPrefix(got, "ab"+outputNotice) || !strings.Contains(got, "Could not save") || !utf8.ValidString(got) {
				t.Fatalf("spill failure lost prefix or notice: %q", got)
			}
		})
	}
}

func openOutputTools(t *testing.T, adapter *Agent, workspace sandbox.Workspace, options run.Options) []agent.AgentTool {
	t.Helper()
	loadout, closeTools, err := adapter.openTools(t.Context(), run.Input{
		OwnerID: "owner", Payload: run.Payload{Options: options},
	}, workspace, &stepToolControl{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeTools)
	return loadout.tools
}

func callOutputTool(t *testing.T, tools []agent.AgentTool, name string, args map[string]any) agent.AgentToolResult {
	t.Helper()
	for _, tool := range tools {
		if tool.Name == name {
			result, err := tool.Execute(t.Context(), "tool", args, nil)
			if err != nil {
				t.Fatal(err)
			}
			return result
		}
	}
	t.Fatalf("missing tool %q", name)
	return agent.AgentToolResult{}
}

func TestMCPOutputSpillsThroughAgent(t *testing.T) {
	full := strings.Repeat("output line\n", 2500)
	server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	sdk.AddTool(server, &sdk.Tool{Name: "report"}, func(_ context.Context, _ *sdk.CallToolRequest,
		_ struct{},
	) (*sdk.CallToolResult, any, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: full}}}, nil, nil
	})
	fixture := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil))
	t.Cleanup(fixture.Close)
	remote := mcp.NewServers(settings.MCPConfig{{Name: "fixture", URL: fixture.URL}}, fixture.Client(), nil)
	adapter := New(nil, "fixture", remote)
	workspace := &outputWorkspace{t: t}
	tools := openOutputTools(t, adapter, workspace, run.Options{CustomTools: true, MCPServers: []string{"fixture"}})
	if len(tools) != 1 || !strings.HasPrefix(tools[0].Name, "mcp_") {
		t.Fatalf("unexpected MCP tools: %v", tools)
	}
	result := callOutputTool(t, tools, tools[0].Name, nil)
	if result.IsError {
		t.Fatal("MCP result became an error")
	}
	output := ai.ContentText(result.Content)
	filename := assertSpilledOutput(t, workspace, output, full[:sandbox.DefaultOutputLimit], full)
	card := toolOutput(result.Content)
	if len(card) > partBytes || !strings.HasSuffix(card, filename) {
		t.Fatalf("transcript card lost spill path: bytes=%d", len(card))
	}
}

func TestReadOutputOverflowCanRepeat(t *testing.T) {
	const limit = 1024
	full := strings.Repeat("long output\n", 200)
	workspace := &outputWorkspace{t: t, files: map[string]string{"report": full}}
	tools := openOutputTools(t, New(nil, "fixture", nil).WithToolOutputLimit(limit), workspace, run.Options{})
	first := callOutputTool(t, tools, "read", map[string]any{"path": "report"})
	firstPath := assertSpilledOutput(t, workspace, ai.ContentText(first.Content), full[:limit], full)
	workspace.result = sandbox.Result{Stdout: workspace.files[firstPath]}
	second := callOutputTool(t, tools, "bash", map[string]any{"command": "cat " + firstPath})
	formatted := "Exit code: 0\nstdout:\n" + full + "\nstderr:\n"
	secondPath := assertSpilledOutput(t, workspace, ai.ContentText(second.Content), formatted[:limit], formatted)
	if secondPath == firstPath {
		t.Fatal("recursive overflow reused its input path")
	}
}

func TestBashDurableOutputDoesNotSpillAgain(t *testing.T) {
	const (
		limit      = 1024
		stdoutPath = "/tmp/.shinona-jobs/fixture/stdout"
		stderrPath = "/tmp/.shinona-jobs/fixture/stderr"
	)
	for _, tc := range []struct {
		name      string
		exit      int
		truncated bool
		limit     int
	}{
		{"truncated success", 0, true, limit},
		{"truncated failure", 1, true, limit},
		{"clipped failure", 1, false, sandbox.DefaultOutputLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := &outputWorkspace{t: t, result: sandbox.Result{
				ExitCode: tc.exit, Truncated: tc.truncated,
				Stdout: strings.Repeat("x", 4096), Stderr: strings.Repeat("y", 4096),
				StdoutPath: stdoutPath, StderrPath: stderrPath, StdoutBytes: 8192, StderrBytes: 8192,
			}}
			tools := openOutputTools(t, New(nil, "fixture", nil).WithToolOutputLimit(tc.limit), workspace, run.Options{})
			result := callOutputTool(t, tools, "bash", map[string]any{"command": "inspect"})
			output := ai.ContentText(result.Content)
			prefix, notice, found := strings.Cut(output, outputNotice)
			if result.IsError != (tc.exit != 0) || workspace.command.StdoutLimit != tc.limit || workspace.calls != 0 ||
				!found || !strings.Contains(notice, "stdout (8192 bytes): "+stdoutPath) || !strings.HasSuffix(notice, stderrPath) {
				t.Fatalf("incorrect durable output: prefix=%q notice=%q, calls=%d", prefix, notice, workspace.calls)
			}
			if tc.exit == 0 {
				full := "Exit code: 0\nstdout:\n" + workspace.result.Stdout + "\nstderr:\n" + workspace.result.Stderr
				if prefix != full[:limit] {
					t.Fatal("durable preview did not retain the full leading content")
				}
			} else if !strings.HasPrefix(prefix, "Command exited with code 1.\nstderr:\n") {
				t.Fatal("failure preview lost the command error")
			}
		})
	}
}

func TestBashCombinedOutputSpillsFullFormattedText(t *testing.T) {
	const limit = 1024
	workspace := &outputWorkspace{t: t, result: sandbox.Result{
		Stdout: strings.Repeat("x", 700), Stderr: strings.Repeat("y", 700),
	}}
	tools := openOutputTools(t, New(nil, "fixture", nil).WithToolOutputLimit(limit), workspace, run.Options{})
	result := callOutputTool(t, tools, "bash", map[string]any{"command": "inspect"})
	full := "Exit code: 0\nstdout:\n" + workspace.result.Stdout + "\nstderr:\n" + workspace.result.Stderr
	assertSpilledOutput(t, workspace, ai.ContentText(result.Content), full[:limit], full)
}

func TestPluginOverflowPreservesErrorStatus(t *testing.T) {
	const limit = 1024
	full := strings.Repeat("plugin error\n", 100)
	adapter := New(nil, "fixture", nil).WithToolOutputLimit(limit).WithPluginTools(pluginToolSourceFunc(
		func(context.Context, run.Input) ([]run.Tool, string, func() error, error) {
			return []run.Tool{{
				Name: "plugin_result", Schema: []byte(`{"type":"object"}`),
				Execute: func(context.Context, map[string]any) (run.ToolResult, error) {
					return run.ToolResult{Text: full, IsError: true}, nil
				},
			}}, "", nil, nil
		}))
	workspace := &outputWorkspace{t: t}
	tools := openOutputTools(t, adapter, workspace, run.Options{CustomTools: true})
	result := callOutputTool(t, tools, "plugin_result", nil)
	if !result.IsError {
		t.Fatal("overflow cleared the original error status")
	}
	assertSpilledOutput(t, workspace, ai.ContentText(result.Content), full[:limit], full)

	workspace.fail = true
	result = callOutputTool(t, tools, "plugin_result", nil)
	output := ai.ContentText(result.Content)
	if !result.IsError || !strings.HasPrefix(output, full[:limit]+outputNotice) || !strings.Contains(output, "Could not save") {
		t.Fatal("spill failure lost the original error result")
	}
}

func TestToolOutputLimitDefaultsForNonpositiveValues(t *testing.T) {
	adapter := New(nil, "fixture", nil)
	for _, limit := range []int{0, -1} {
		if got := adapter.WithToolOutputLimit(limit).outputLimit(); got != sandbox.DefaultOutputLimit {
			t.Fatalf("tool output limit = %d for %d", got, limit)
		}
	}
}

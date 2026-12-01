package pigo

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sky-valley/pi/ai"

	"github.com/OXeu/shinona/internal/run"
)

type pluginToolSourceFunc func(context.Context, run.Input) ([]run.Tool, string, func() error, error)

func (f pluginToolSourceFunc) OpenPluginTools(ctx context.Context, input run.Input) ([]run.Tool, string, func() error, error) {
	return f(ctx, input)
}

type mcpToolSourceFunc func(context.Context, string, []string) ([]run.Tool, func() error, error)

func (f mcpToolSourceFunc) Open(ctx context.Context, owner string, names []string) ([]run.Tool, func() error, error) {
	return f(ctx, owner, names)
}

func TestSystemMessageReachesModelWithXML(t *testing.T) {
	system := &run.SystemMessage{Kind: "notice", Title: "A & B"}
	const text = "</system-message>"
	const want = `<system-message type="notice" title="A &amp; B">&lt;/system-message&gt;</system-message>`

	history, err := conversationHistory([]run.Exchange{{Prompt: text, System: system}}, ai.Model{})
	if err != nil || len(history.messages) != 1 {
		t.Fatalf("model history: %+v, %v", history, err)
	}
	replayed, ok := history.messages[0].(ai.UserMessage)
	if got := ai.ContentText(replayed.Content); !ok || got != want {
		t.Errorf("model history input = %s, want %s", got, want)
	}

	for _, mode := range []string{"Run", "RunStep"} {
		t.Run(mode, func(t *testing.T) {
			testSystemMessageTurn(t, mode)
		})
	}
}

func testSystemMessageTurn(t *testing.T, mode string) {
	t.Helper()
	const pluginPrompt = "Use the notice tool to acknowledge notices."
	const customPrompt = "Respond only to events from this project."
	const toolName = "plugin_notice"
	const toolOutput = "Notice acknowledged."
	const answer = "Done."
	current := &run.SystemMessage{Kind: "webhook-destroyed", WebhookName: "A & B"}
	previous := &run.SystemMessage{Kind: "a2a", CallerAgentID: "peer"}
	input := run.Input{
		RunID: "turn", OwnerID: "owner", SessionID: "session", Prompt: "</system-message>",
		Payload: run.Payload{
			System: current, Options: run.Options{CustomTools: true, Tools: []string{}, SystemPrompt: customPrompt},
		},
		History: []run.Exchange{{Prompt: "Hello <agent>", System: previous, Output: "Earlier reply."}},
	}
	var requests, executions atomic.Int32
	endpoint := stepEndpoint(t, func(request stepRequest) string {
		checkSystemMessageRequest(t, request, pluginPrompt, customPrompt)
		if len(request.Tools) != 1 || !strings.Contains(string(request.Tools[0]), `"name":"plugin_notice"`) {
			t.Errorf("model received unexpected tools: %s", request.Tools)
		}
		if requests.Add(1) == 1 {
			return stepTools(stepToolCall("notice", toolName, `{"message":"ack"}`))
		}
		if !strings.Contains(string(request.Messages), toolOutput) {
			t.Errorf("model did not receive tool output: %s", request.Messages)
		}
		return stepAnswer(answer)
	})
	var opens, releases int
	source := pluginToolSourceFunc(func(_ context.Context, got run.Input) ([]run.Tool, string, func() error, error) {
		opens++
		if got.OwnerID != input.OwnerID || got.RunID != input.RunID || got.Payload.System != current {
			t.Errorf("plugin provider input = %+v", got)
		}
		tool := run.Tool{
			Name: toolName, Schema: json.RawMessage(`{"type":"object","properties":{"message":{"type":"string"}}}`),
			Execute: func(_ context.Context, args map[string]any) (run.ToolResult, error) {
				executions.Add(1)
				if args["message"] != "ack" {
					t.Errorf("plugin arguments = %v", args)
				}
				return run.ToolResult{Text: toolOutput}, nil
			},
		}
		return []run.Tool{tool}, pluginPrompt, func() error { releases++; return nil }, nil
	})
	adapter := New(endpoint, "fixture", nil).WithPluginTools(source)
	if mode == "Run" {
		result, err := adapter.Run(t.Context(), input, nil)
		if err != nil || result.Output != answer || opens != 1 || releases != 1 {
			t.Fatalf("Run output = %q, err = %v, opened = %d, released = %d", result.Output, err, opens, releases)
		}
	} else {
		first, err := adapter.RunStep(t.Context(), input, nil)
		if err != nil || first.Outcome != run.StepContinue || first.Checkpoint == nil || opens != 1 || releases != 1 {
			t.Fatalf("first step outcome = %v, err = %v, opened = %d, released = %d", first.Outcome, err, opens, releases)
		}
		input.Checkpoint = first.Checkpoint
		last, err := adapter.RunStep(t.Context(), input, nil)
		if err != nil || last.Outcome != run.StepDone || last.Result.Output != answer || opens != 2 || releases != 2 {
			t.Fatalf("resumed step = %+v, err = %v, opened = %d, released = %d", last, err, opens, releases)
		}
	}
	if requests.Load() != 2 || executions.Load() != 1 {
		t.Fatalf("model requests = %d, plugin executions = %d", requests.Load(), executions.Load())
	}
}

func checkSystemMessageRequest(t *testing.T, request stepRequest, pluginPrompt, customPrompt string) {
	t.Helper()
	var messages []struct {
		Role    string
		Content json.RawMessage
	}
	if err := json.Unmarshal(request.Messages, &messages); err != nil {
		t.Errorf("decode model messages: %v", err)
		return
	}
	var userMessages []string
	var prompt string
	for _, message := range messages {
		switch message.Role {
		case "user":
			var content string
			if err := json.Unmarshal(message.Content, &content); err != nil {
				var blocks []struct{ Type, Text string }
				if err := json.Unmarshal(message.Content, &blocks); err != nil || len(blocks) != 1 || blocks[0].Type != "text" {
					t.Errorf("unexpected user message content: %s (%v)", message.Content, err)
					continue
				}
				content = blocks[0].Text
			}
			userMessages = append(userMessages, content)
		case "system", "developer":
			if err := json.Unmarshal(message.Content, &prompt); err != nil {
				t.Errorf("decode system prompt: %v", err)
			}
		}
	}
	want := []string{
		`<system-message type="a2a" caller_agent_id="peer">Hello &lt;agent&gt;</system-message>`,
		`<system-message type="webhook-destroyed" webhook_name="A &amp; B">&lt;/system-message&gt;</system-message>`,
	}
	if !slices.Equal(userMessages, want) {
		t.Errorf("model user messages = %q, want %q", userMessages, want)
	}
	suffix := "\n\n" + pluginPrompt + "\n\n" + systemMessagePrompt + "\n\n## Custom instructions\n\n" + customPrompt
	if !strings.HasSuffix(prompt, suffix) {
		t.Errorf("model system prompt = %q, want suffix %q", prompt, suffix)
	}
}

func TestAgentUsesPinOptions(t *testing.T) {
	const prompt = "Respond only to events from this project."
	for _, test := range []struct {
		name     string
		options  run.Options
		system   *run.SystemMessage
		want     []string
		opens    bool
		explains bool
	}{
		{
			name:    "selected builtins",
			options: run.Options{CustomTools: true, Permission: run.ReadOnly, Tools: []string{"write", "bash"}},
			want:    []string{"write", "bash"}, opens: true, explains: true,
		},
		{
			name:    "empty selection",
			options: run.Options{CustomTools: true, Permission: run.Workspace, Tools: []string{}},
			opens:   true, explains: true,
		},
		{
			name:    "nil selection",
			options: run.Options{CustomTools: true, Permission: run.Workspace},
			opens:   true, explains: true,
		},
		{
			name:    "A2A",
			options: run.Options{A2A: true, Permission: run.ReadOnly},
			want:    []string{"read"}, opens: true, explains: true,
		},
		{
			name:    "webhook",
			options: run.Options{Webhook: true, Permission: run.ReadOnly},
			want:    []string{"read"}, opens: true, explains: true,
		},
		{
			name: "system event with no plugin switches", options: run.Options{Permission: run.ReadOnly},
			system: &run.SystemMessage{Kind: "notice"}, want: []string{"read"}, explains: true,
		},
		{
			name: "default tools", options: run.Options{Permission: run.Workspace, Tools: []string{"read"}},
			want: []string{"read", "write", "bash"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			opened := false
			adapter := New(nil, "", nil).WithPluginTools(pluginToolSourceFunc(
				func(context.Context, run.Input) ([]run.Tool, string, func() error, error) {
					opened = true
					return nil, "", nil, nil
				}))
			test.options.SystemPrompt = prompt
			loadout, closeTools, err := adapter.openTools(t.Context(), run.Input{
				Payload: run.Payload{Options: test.options, System: test.system},
			}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			closeTools()
			var names []string
			for _, tool := range loadout.tools {
				names = append(names, tool.Name)
			}
			if !slices.Equal(names, test.want) || opened != test.opens {
				t.Errorf("tools = %v, plugin opened = %t, want %v and %t", names, opened, test.want, test.opens)
			}
			if got := strings.Contains(loadout.prompt, systemMessagePrompt); got != test.explains {
				t.Errorf("system message guidance present = %t, want %t", got, test.explains)
			}
			if !strings.HasSuffix(loadout.prompt, "\n\n## Custom instructions\n\n"+prompt) {
				t.Errorf("custom instructions missing from end of prompt: %q", loadout.prompt)
			}
		})
	}
}

func TestPluginToolReleaseOnError(t *testing.T) {
	openFailure := errors.New("plugin open failed")
	for _, test := range []struct {
		name       string
		schema     string
		openErr    error
		wantErr    error
		wantDetail string
	}{
		{name: "provider error", openErr: openFailure, wantErr: openFailure, wantDetail: "plugin open failed"},
		{name: "invalid schema", schema: `[`, wantDetail: `decode tool "plugin_notice" schema`},
		{name: "model error", schema: `{"type":"object"}`, wantErr: run.ErrModelResponse, wantDetail: "unexpected model request"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var releases []string
			adapter := scriptedAgent(t).WithPluginTools(pluginToolSourceFunc(
				func(context.Context, run.Input) ([]run.Tool, string, func() error, error) {
					return []run.Tool{{Name: "plugin_notice", Schema: json.RawMessage(test.schema)}}, "", func() error {
						releases = append(releases, "plugin")
						return errors.New("release failed")
					}, test.openErr
				}))
			adapter.remote = mcpToolSourceFunc(func(context.Context, string, []string) ([]run.Tool, func() error, error) {
				return nil, func() error { releases = append(releases, "MCP"); return nil }, nil
			})
			_, err := adapter.Run(t.Context(), run.Input{Payload: run.Payload{Options: run.Options{
				CustomTools: true, MCPServers: []string{"fixture"},
			}}}, nil)
			if err == nil || (test.wantErr != nil && !errors.Is(err, test.wantErr)) || !strings.Contains(err.Error(), test.wantDetail) {
				t.Errorf("Run error = %v, want %q", err, test.wantDetail)
			}
			if !slices.Equal(releases, []string{"plugin", "MCP"}) {
				t.Errorf("releases = %v, want plugin then MCP", releases)
			}
		})
	}
}

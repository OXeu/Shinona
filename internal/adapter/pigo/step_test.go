package pigo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sky-valley/pi/ai"

	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

type stepRequest struct {
	Messages json.RawMessage
	Tools    []json.RawMessage
}

func stepEndpoint(t *testing.T, answer func(stepRequest) string) *Endpoint {
	t.Helper()
	client := &http.Client{Transport: completionTransport(func(request *http.Request) (*http.Response, error) {
		if request.Method == http.MethodGet {
			return stepResponse(`{"data":[{"id":"fixture","context_length":50000}]}`), nil
		}
		defer request.Body.Close()
		var body stepRequest
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			return nil, err
		}
		return stepResponse(answer(body)), nil
	})}
	endpoint, err := NewEndpoint("https://model.example.test/v1", "fixture", client)
	if err != nil {
		t.Fatal(err)
	}
	return endpoint
}

func stepResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)),
	}
}

func stepToolCall(id, name, args string) string {
	return fmt.Sprintf(`{"id":%q,"type":"function","function":{"name":%q,"arguments":%q}}`, id, name, args)
}

func stepTools(calls ...string) string {
	return `{"choices":[{"message":{"role":"assistant","tool_calls":[` + strings.Join(calls, ",") +
		`]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`
}

func stepAnswer(text string) string {
	return fmt.Sprintf(`{"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],
		"usage":{"prompt_tokens":12,"completion_tokens":2,"total_tokens":14}}`, text)
}

type stepWorkspace struct {
	sandbox.Workspace
	execute func(context.Context, string, sandbox.DurableExecOptions) (sandbox.Result, error)
}

func (w stepWorkspace) ExecDurable(ctx context.Context, id string, _ sandbox.Command,
	opts sandbox.DurableExecOptions,
) (sandbox.Result, error) {
	return w.execute(ctx, id, opts)
}

func TestPiStepContinuesAcrossAgents(t *testing.T) {
	var requests atomic.Int32
	endpoint := stepEndpoint(t, func(body stepRequest) string {
		if requests.Add(1) == 1 {
			return stepTools(stepToolCall("shell", "bash", `{"command":"printf ok"}`))
		}
		for _, want := range []string{"The initial prompt.", `"tool_call_id":"shell"`, "sandbox output"} {
			if !strings.Contains(string(body.Messages), want) {
				t.Errorf("resumed model request omitted %q", want)
			}
		}
		return stepAnswer("Done.")
	})
	var checkpoints []run.StepCheckpoint
	input := run.Input{Prompt: "The initial prompt.", RunID: "turn", SaveCheckpoint: func(_ context.Context, c run.StepCheckpoint) error {
		checkpoints = append(checkpoints, c)
		return nil
	}}
	ws := stepWorkspace{execute: func(_ context.Context, id string, _ sandbox.DurableExecOptions) (sandbox.Result, error) {
		if id != "turn:shell" || len(checkpoints) != 1 || !strings.Contains(string(checkpoints[0].AgentMessages), "shell") {
			t.Error("bash started before its tool call was checkpointed")
		}
		return sandbox.Result{Stdout: "sandbox output"}, nil
	}}
	first := runPiStep(t, endpoint, input, ws, run.StepContinue)
	if requests.Load() != 1 || first.StepIndex != 1 || len(checkpoints) != 2 || first.Checkpoint.Parts[0].Status != string(run.Succeeded) {
		t.Fatalf("first step = %+v, checkpoints = %d, requests = %d", first, len(checkpoints), requests.Load())
	}
	input.Checkpoint = first.Checkpoint
	last := runPiStep(t, endpoint, input, ws, run.StepDone)
	if requests.Load() != 2 || last.Result.Output != "Done." || len(last.Result.Parts) != 1 ||
		last.Result.TokenUsage == nil || *last.Result.TokenUsage != (run.TokenUsage{Input: 22, Output: 4}) {
		t.Fatalf("completed step = %+v", last)
	}
}

func TestPiStepResumesOnlyUnfinishedTools(t *testing.T) {
	var requests atomic.Int32
	endpoint := stepEndpoint(t, func(stepRequest) string {
		if requests.Add(1) == 1 {
			return stepTools(stepToolCall("one", "bash", `{"command":"printf first"}`),
				stepToolCall("two", "bash", `{"command":"printf second"}`))
		}
		return stepAnswer("Both finished.")
	})
	for _, detachID := range []string{"one", "two"} {
		t.Run(detachID, func(t *testing.T) {
			requests.Store(0)
			var calls []string
			started := make(map[string]bool)
			var latest run.StepCheckpoint
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ws := stepWorkspace{execute: func(ctx context.Context, id string, options sandbox.DurableExecOptions) (sandbox.Result, error) {
				calls = append(calls, id)
				reattached := started[id]
				started[id] = true
				if id == detachID && !reattached {
					cancel()
					if options.KillOnCancel(ctx) {
						t.Error("yield tried to kill the detached command")
					}
					return sandbox.Result{}, sandbox.ErrDurableDetached
				}
				return sandbox.Result{Stdout: id + " output"}, nil
			}}
			input := run.Input{Prompt: "Run both commands.", IsYieldCancel: func() bool { return ctx.Err() != nil },
				SaveCheckpoint: func(_ context.Context, c run.StepCheckpoint) error { latest = c; return nil }}
			yielded, err := New(endpoint, "fixture", nil).RunStep(ctx, input, ws)
			if yielded.Outcome != run.StepYielded || yielded.Checkpoint == nil || requests.Load() != 1 {
				t.Fatalf("detached step = %+v (%v)", yielded, err)
			}
			_, pending := decodePending(t, latest)
			if len(pending) == 0 || pending[0].ID != detachID {
				t.Fatalf("pending tools after yield = %+v", pending)
			}
			input.Checkpoint, input.IsYieldCancel = yielded.Checkpoint, nil
			resumed := runPiStep(t, endpoint, input, ws, run.StepContinue)
			want := []string{"one", "two", "two"}
			if detachID == "one" {
				want = []string{"one", "one", "two"}
			}
			if requests.Load() != 1 || !slices.Equal(calls, want) || resumed.StepIndex != 2 {
				t.Fatalf("resume issued %d requests and calls %v", requests.Load(), calls)
			}
			input.Checkpoint = resumed.Checkpoint
			runPiStep(t, endpoint, input, ws, run.StepDone)
		})
	}
}

func decodePending(t *testing.T, checkpoint run.StepCheckpoint) (*ai.AssistantMessage, []ai.ToolCall) {
	t.Helper()
	messages, err := appendMessages(nil, checkpoint.AgentMessages)
	if err != nil {
		t.Fatal(err)
	}
	return pendingToolCalls(messages)
}

func TestPiStepPreservesRenderedUIPart(t *testing.T) {
	var requests atomic.Int32
	endpoint := stepEndpoint(t, func(stepRequest) string {
		if requests.Add(1) == 1 {
			return stepTools(stepToolCall("view", "render_ui", `{"source":"export default view","summary":"Example view"}`))
		}
		return stepAnswer("View ready.")
	})
	input := run.Input{Prompt: "Render a view.", Payload: run.Payload{Options: run.Options{ArrowJS: true}}}
	first := runPiStep(t, endpoint, input, nil, run.StepContinue)
	input.Checkpoint = first.Checkpoint
	last := runPiStep(t, endpoint, input, nil, run.StepDone)
	if len(last.Result.Parts) != 1 || last.Result.Parts[0].Kind != "ui" ||
		last.Result.Parts[0].Text != "Example view" || !strings.Contains(last.Result.Parts[0].Output, "export default view") ||
		!slices.Equal(first.Checkpoint.Parts, last.Result.Parts) {
		t.Fatalf("UI parts after resume = %+v", last.Result.Parts)
	}
}

func TestPiStepCarriesCompactionThroughLaterSteps(t *testing.T) {
	const oldDetail = "Old workspace details. "
	const summary = "Pi summarized the old workspace details."
	var summaries, replies atomic.Int32
	endpoint := stepEndpoint(t, func(body stepRequest) string {
		if len(body.Tools) == 0 {
			summaries.Add(1)
			return stepAnswer(summary)
		}
		if messages := string(body.Messages); !strings.Contains(messages, summary) || strings.Contains(messages, oldDetail) {
			t.Error("model request did not use the compacted context")
		}
		if replies.Add(1) == 1 {
			return stepTools(stepToolCall("read", "read", `{"path":"answer.txt"}`))
		}
		return stepAnswer("Compaction preserved.")
	})
	if _, err := endpoint.Catalog(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	input := run.Input{Prompt: "Continue.", History: []run.Exchange{
		{Prompt: "Inspect the workspace.", Output: strings.Repeat(oldDetail, 5000)},
		{Prompt: "Keep the test context.", Output: strings.Repeat("recent ", 12000)},
	}}
	ws := &recordingWorkspace{path: "answer.txt", text: "Retained latest tool result."}
	first := runPiStep(t, endpoint, input, ws, run.StepContinue)
	_, boundary, err := decodeCompactedContext(first.Checkpoint.CompactedContext)
	summariesAfterFirst := summaries.Load()
	if err != nil || boundary == 0 || summariesAfterFirst == 0 {
		t.Fatalf("initial compaction boundary = %d, summary calls = %d, error = %v", boundary, summaries.Load(), err)
	}
	input.Checkpoint = first.Checkpoint
	last := runPiStep(t, endpoint, input, ws, run.StepDone)
	messages, finalBoundary, err := decodeCompactedContext(last.Result.CompactedContext)
	if err != nil || finalBoundary != boundary || finalBoundary >= len(messages) || summaries.Load() != summariesAfterFirst ||
		!strings.Contains(string(last.Result.CompactedContext), "Compaction preserved.") {
		t.Fatalf("resumed compaction boundary = %d, summary calls = %d, error = %v", finalBoundary, summaries.Load(), err)
	}
}

func TestPiStepCheckpointsSteeringBetweenRequestsAndAtFinish(t *testing.T) {
	const prompt = "The initial prompt."
	betweenSteps := []string{"First tool instruction.", "Second tool instruction."}
	atFinish := []string{"First follow-up.", "Second follow-up."}
	assertOrdered := func(encoded string, want ...string) {
		t.Helper()
		previous := -1
		for _, text := range want {
			position := strings.Index(encoded, text)
			if position <= previous || strings.Count(encoded, text) != 1 {
				t.Errorf("missing, duplicate, or out-of-order message %q in %s", text, encoded)
			}
			previous = position
		}
	}
	var requests atomic.Int32
	endpoint := stepEndpoint(t, func(body stepRequest) string {
		messages := string(body.Messages)
		switch requests.Add(1) {
		case 1:
			assertOrdered(messages, prompt)
			return stepTools(stepToolCall("read", "read", `{"path":"answer.txt"}`))
		case 2:
			assertOrdered(messages, slices.Concat([]string{prompt}, betweenSteps)...)
			return stepAnswer("First answer.")
		default:
			assertOrdered(messages, slices.Concat([]string{prompt}, betweenSteps, atFinish)...)
			return stepAnswer("Final answer.")
		}
	})
	var waiting []string
	input := run.Input{Prompt: prompt, DrainSteering: func(context.Context) ([]string, error) {
		batch := waiting
		waiting = nil
		return batch, nil
	}, SaveCheckpoint: func(_ context.Context, c run.StepCheckpoint) error {
		if data := string(c.AgentMessages); strings.Contains(data, "First answer.") && !strings.Contains(data, atFinish[0]) {
			waiting = atFinish
		}
		return nil
	}}
	ws := &recordingWorkspace{path: "answer.txt", text: "tool output"}
	first := runPiStep(t, endpoint, input, ws, run.StepContinue)
	input.Checkpoint = first.Checkpoint
	waiting = betweenSteps
	second := runPiStep(t, endpoint, input, ws, run.StepContinue)
	input.Checkpoint = second.Checkpoint
	last := runPiStep(t, endpoint, input, ws, run.StepDone)
	encoded := string(last.Result.AgentMessages)
	assertOrdered(encoded, slices.Concat(betweenSteps, atFinish)...)
	if strings.Contains(encoded, prompt) || last.Result.Output != "Final answer." || requests.Load() != 3 {
		t.Fatalf("resumed transcript = %s, model requests = %d", encoded, requests.Load())
	}
}

func runPiStep(t *testing.T, endpoint *Endpoint, input run.Input, ws sandbox.Workspace, want run.StepOutcome) run.StepResult {
	t.Helper()
	step, err := New(endpoint, "fixture", nil).RunStep(t.Context(), input, ws)
	if err != nil || step.Outcome != want {
		t.Fatalf("step outcome = %d, want %d, error = %v", step.Outcome, want, err)
	}
	return step
}

func TestPiStepKillsDurableCommandOnUserStop(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	endpoint := stepEndpoint(t, func(stepRequest) string {
		return stepTools(stepToolCall("shell", "bash", `{"command":"printf ok"}`))
	})
	ws := stepWorkspace{execute: func(ctx context.Context, _ string, options sandbox.DurableExecOptions) (sandbox.Result, error) {
		stop()
		if !options.KillOnCancel(ctx) {
			t.Error("user stop detached the running command")
		}
		return sandbox.Result{}, ctx.Err()
	}}
	step, err := New(endpoint, "fixture", nil).RunStep(ctx, run.Input{Prompt: "Run the command."}, ws)
	if step.Outcome != run.StepStopped || step.Checkpoint == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped step = %+v, error = %v", step, err)
	}
	if _, pending := decodePending(t, *step.Checkpoint); len(pending) != 1 || pending[0].ID != "shell" {
		t.Fatalf("stop fabricated a result for the canceled tool: %v", pending)
	}
}

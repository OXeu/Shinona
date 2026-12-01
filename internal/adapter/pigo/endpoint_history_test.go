package pigo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/run"
)

func TestCompatibleEndpointReplaysAcrossModelChanges(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Messages json.RawMessage }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if messages := string(request.Messages); !strings.Contains(messages, "Previous visible reply.") ||
			strings.Contains(messages, "Previous private reasoning.") {
			t.Errorf("expected Pi to preserve the previous reply and drop the other model's reasoning: %s", messages)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"Current reply."},"finish_reason":"stop"}]}`+
			"\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	endpoint, err := NewEndpoint(server.URL, "fixture", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	result, err := New(endpoint, "current-model", nil).Run(t.Context(), run.Input{
		Prompt: "Continue.",
		History: []run.Exchange{{Prompt: "Start.", AgentMessages: []byte(`[
			{"role":"assistant","api":"openai-completions","provider":"openai","model":"previous-model","stopReason":"stop","content":[
				{"type":"thinking","thinking":"Previous private reasoning.","thinkingSignature":"reasoning_content"},
				{"type":"text","text":"Previous visible reply."}
			]}
		]`)}},
	}, &recordingWorkspace{})
	if err != nil || result.Output != "Current reply." {
		t.Fatalf("continue after model change: %q, %v", result.Output, err)
	}
}

func TestAgentRestoresPiCompactedContext(t *testing.T) {
	const oldDetail = "Old workspace details. "
	const summary = "Pi summarized the old workspace details."
	const extendedSummary = "Pi merged the saved summary with newer history."
	const hostInstruction = "Do not pass host instructions into a workspace."
	home := t.TempDir()
	t.Setenv("HOME", home)
	agentDir := filepath.Join(home, ".pi", "agent")
	if err := os.MkdirAll(agentDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "AGENTS.md"), []byte(hostInstruction), 0600); err != nil {
		t.Fatal(err)
	}
	var summaries, replies atomic.Int32
	var extending, merged atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET /models", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"data":[{"id":"fixture","context_length":50000}]}`)
	})
	mux.HandleFunc("POST /chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages json.RawMessage
			Tools    []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("Pi's model and summary requests must both use the account credential")
		}
		response := "Current answer."
		messages := string(request.Messages)
		if strings.Contains(messages, hostInstruction) {
			t.Error("Pi included host instructions in a model request")
		}
		switch {
		case len(request.Tools) == 0:
			summaries.Add(1)
			response = summary
			if extending.Load() {
				messages = strings.NewReplacer(`\u003c`, "<", `\u003e`, ">").Replace(messages)
				_, previous, start := strings.Cut(messages, `<previous-summary>\n`)
				previous, _, end := strings.Cut(previous, `\n</previous-summary>`)
				if start && end && strings.Contains(previous, summary) {
					merged.Store(true)
				}
				response = extendedSummary
			}
		case extending.Load():
			if !strings.Contains(messages, extendedSummary) ||
				!strings.Contains(messages, "Retain the latest instructions.") || strings.Contains(messages, oldDetail) {
				t.Error("regular request did not use the extended checkpoint and latest instructions")
			}
		case !strings.Contains(messages, summary) ||
			!strings.Contains(messages, "Keep this recent message.") || strings.Contains(messages, oldDetail):
			t.Errorf("regular request should use the Pi summary and recent messages without the summarized prefix (message bytes=%d)", len(messages))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\n", response)
		if len(request.Tools) != 0 && replies.Add(1) == 1 {
			_, _ = fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":12000,\"completion_tokens\":5,\"total_tokens\":12005}}\n\n")
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	endpoint, err := NewEndpoint(server.URL, "fixture", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if _, err := endpoint.Catalog(ctx, false); err != nil {
		t.Fatal(err)
	}
	history := []run.Exchange{
		{Prompt: "Inspect the workspace.", Output: strings.Repeat(oldDetail, 5000)},
		{Prompt: "Keep the test context.", Output: "Keep this recent message. " + strings.Repeat("recent ", 12000)},
	}
	result, err := New(endpoint, "fixture", nil).Run(ctx, run.Input{Prompt: "Continue.", History: history}, &recordingWorkspace{})
	if err != nil || result.Output != "Current answer." || summaries.Load() == 0 || len(result.CompactedContext) == 0 {
		t.Fatalf("Pi did not compact the original context: output=%q, summaries=%d, error=%v", result.Output, summaries.Load(), err)
	}
	summaryCount := summaries.Load()
	// Pi's message decoder ignores the added boundary field. A snapshot saved
	// without it must remain readable and avoid repeating the same summary.
	legacyMessages, err := appendMessages(nil, result.CompactedContext)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := json.Marshal(legacyMessages)
	if err != nil {
		t.Fatal(err)
	}
	legacyRun, err := New(endpoint, "fixture", nil).Run(ctx, run.Input{Prompt: "Legacy follow-up.",
		History: []run.Exchange{{CompactedContext: legacy}}}, &recordingWorkspace{})
	if err != nil || legacyRun.Output != "Current answer." || summaries.Load() != summaryCount || len(legacyRun.CompactedContext) != 0 {
		t.Fatalf("could not resume the original snapshot format: output=%q, summaries=%d, error=%v", legacyRun.Output, summaries.Load(), err)
	}
	history = append(history, run.Exchange{
		Prompt: "Continue.", Output: result.Output, AgentMessages: result.AgentMessages, CompactedContext: result.CompactedContext,
	})
	// Without the measured usage after compaction, Pi estimates this prompt
	// plus the saved history above its window and summarizes again on resume.
	followUp := "Follow up. " + strings.Repeat("follow-up ", 8200)
	resumed, err := New(endpoint, "fixture", nil).Run(ctx, run.Input{Prompt: followUp, History: history}, &recordingWorkspace{})
	if err != nil || resumed.Output != "Current answer." || summaries.Load() != summaryCount {
		t.Fatalf("restoring the saved Pi context summarized the same messages again or failed: output=%q, summaries=%d, error=%v",
			resumed.Output, summaries.Load(), err)
	}
	if len(resumed.CompactedContext) != 0 {
		t.Fatal("restoring a checkpoint wrote a redundant snapshot")
	}

	extending.Store(true)
	history = append(history,
		run.Exchange{Prompt: followUp, Output: resumed.Output, AgentMessages: resumed.AgentMessages},
		run.Exchange{Prompt: "Read another report.", Output: strings.Repeat("More workspace output. ", 4000)},
		run.Exchange{Prompt: "Retain the latest instructions.", Output: "Ready."},
	)
	input := run.Input{Prompt: "Continue the investigation.", History: history}
	extended, err := New(endpoint, "fixture", nil).Run(ctx, input, &recordingWorkspace{})
	if err != nil || extended.Output != "Current answer." || summaries.Load() == summaryCount ||
		!strings.Contains(string(extended.CompactedContext), extendedSummary) {
		t.Fatalf("Pi did not extend the saved checkpoint: output=%q, summaries=%d, error=%v", extended.Output, summaries.Load(), err)
	}
	if !merged.Load() {
		t.Fatal("Pi did not receive the saved summary as its previous checkpoint")
	}
}

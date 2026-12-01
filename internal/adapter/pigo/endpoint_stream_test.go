package pigo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/run"
)

func TestAgentReportsModelInactivityWithPartialOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Partial answer.\"}}]}\n\n")
		controller := http.NewResponseController(w)
		if err := controller.Flush(); err != nil {
			return
		}
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		updates := 0
		for {
			select {
			case <-r.Context().Done():
				return
			case <-ticker.C:
				// Repeated or corrected counts must not keep an idle response alive.
				updates++
				generated := 2 + updates%2
				_, _ = fmt.Fprintf(w, ": keepalive\n\n"+
					`data: {"choices":[{"index":0,"delta":{"content":""}}],`+
					`"usage":{"prompt_tokens":10,"completion_tokens":%d,"total_tokens":%d}}`+"\n\n",
					generated, 10+generated)
				if err := controller.Flush(); err != nil {
					return
				}
			}
		}
	}))
	defer server.Close()
	endpoint, err := NewEndpoint(server.URL, "fixture", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	endpoint.completionIdle = 150 * time.Millisecond
	result, err := runSteps(ctx, New(endpoint, "fixture", nil), run.Input{Prompt: "Explain."}, &recordingWorkspace{})
	if !errors.Is(err, run.ErrModelIdle) || len(result.Parts) != 1 || result.Parts[0].Text != "Partial answer." {
		t.Fatalf("model idle timeout should preserve the partial response: %+v, %v", result.Parts, err)
	}
}

func TestAgentAllowsGenerationReportedBeforeVisibleOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		controller := http.NewResponseController(w)
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		for tokens := 1; tokens <= 12; tokens++ {
			select {
			case <-r.Context().Done():
				return
			case <-ticker.C:
			}
			_, _ = fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{},"usage":{"prompt_tokens":10,"completion_tokens":%d}}]}`+
				"\n\n", tokens)
			if err := controller.Flush(); err != nil {
				return
			}
		}
		_, _ = fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"Answer."},"finish_reason":"stop"}]}`+
			"\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	endpoint, err := NewEndpoint(server.URL, "fixture", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	endpoint.completionIdle = 150 * time.Millisecond
	result, err := runSteps(ctx, New(endpoint, "fixture", nil), run.Input{Prompt: "Explain."}, &recordingWorkspace{})
	if err != nil || result.Output != "Answer." || result.ContextTokens != 22 {
		t.Fatalf("model generating before its first visible answer: %q, context tokens=%d, %v", result.Output, result.ContextTokens, err)
	}
}

func TestAgentFinishesAfterDeclaredStopWithoutDoneFrame(t *testing.T) {
	t.Run("HTTP1", func(t *testing.T) { assertModelFinishesWithoutDoneFrame(t, false) })
	t.Run("HTTP2", func(t *testing.T) { assertModelFinishesWithoutDoneFrame(t, true) })
}

func assertModelFinishesWithoutDoneFrame(t *testing.T, http2 bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	closed := make(chan struct{})
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(closed)
		w.Header().Set("Content-Type", "text/event-stream")
		controller := http.NewResponseController(w)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Finished answer.\"},\"finish_reason\":\"stop\"}]}\n\n")
		if err := controller.Flush(); err != nil {
			return
		}
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":20,\"completion_tokens\":5}}\n\n")
		for {
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			if err := controller.Flush(); err != nil {
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-ticker.C:
			}
		}
	}))
	if http2 {
		server.EnableHTTP2 = true
		server.StartTLS()
	} else {
		server.Start()
	}
	defer server.Close()
	endpoint, err := NewEndpoint(server.URL, "fixture", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	endpoint.completionIdle = 180 * time.Millisecond
	result, err := runSteps(ctx, New(endpoint, "fixture", nil), run.Input{Prompt: "Explain."}, &recordingWorkspace{})
	if err != nil || result.Output != "Finished answer." || result.ContextTokens != 25 {
		t.Fatalf("declared completion lost its answer or trailing usage: %q, context tokens=%d, %v", result.Output, result.ContextTokens, err)
	}
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("completed stream left the HTTP response open")
	}
}

func TestAgentPreservesStreamErrorsAfterDeclaredStop(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Answer.\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "event: error\ndata: {\"error\":{\"message\":\"provider could not finalize the response\"}}\n\n")
	}))
	defer server.Close()
	endpoint, err := NewEndpoint(server.URL, "fixture", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	result, err := runSteps(t.Context(), New(endpoint, "fixture", nil), run.Input{Prompt: "Explain."}, &recordingWorkspace{})
	if !errors.Is(err, run.ErrModelResponse) || !strings.Contains(err.Error(), "provider could not finalize the response") ||
		len(result.Parts) != 1 || result.Parts[0].Text != "Answer." {
		t.Fatalf("stream error after a declared stop: %+v, %v", result.Parts, err)
	}
}

func TestModelStreamLimitPreservesPreviouslyDeliveredOutput(t *testing.T) {
	const limit = 1024
	const text = `data: {"choices":[{"index":0,"delta":{"content":"Partial answer."}}]}` + "\n\n"
	const finish = `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"
	for _, tc := range []struct {
		name, padding string
		limited       bool
	}{
		{name: "exact limit", padding: ":" + strings.Repeat(" ", limit-len(text)-len(finish)-3) + "\n\n"},
		{name: "over limit", padding: ":" + strings.Repeat(" ", limit-len(text)) + "\n\n", limited: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, text)
				if err := http.NewResponseController(w).Flush(); err != nil {
					return
				}
				_, _ = io.WriteString(w, tc.padding+finish)
			}))
			t.Cleanup(server.Close)
			endpoint, err := NewEndpoint(server.URL, "fixture", server.Client())
			if err != nil {
				t.Fatal(err)
			}
			endpoint.streamLimit = limit
			result, err := runSteps(t.Context(), New(endpoint, "fixture", nil), run.Input{Prompt: "Explain."}, &recordingWorkspace{})
			if !tc.limited {
				if err != nil || result.Output != "Partial answer." {
					t.Fatalf("completion at the size limit: output=%q, error=%v", result.Output, err)
				}
				return
			}
			if !errors.Is(err, run.ErrModelResponse) || !strings.Contains(err.Error(), "response size limit") ||
				len(result.Parts) != 1 || result.Parts[0].Text != "Partial answer." {
				t.Fatalf("expected a size error and the partial output: %+v, %v", result.Parts, err)
			}
		})
	}
}

func TestModelHTTPErrorBodyHasAnIndependentSizeLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, strings.Repeat("diagnostic text\n", maxModelErrorBytes/16+1))
	}))
	t.Cleanup(server.Close)
	endpoint, err := NewEndpoint(server.URL, "fixture", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = runSteps(t.Context(), New(endpoint, "fixture", nil), run.Input{Prompt: "Explain."}, &recordingWorkspace{})
	if !errors.Is(err, run.ErrModelResponse) || !strings.Contains(err.Error(), "response size limit") ||
		!strings.Contains(err.Error(), "400") {
		t.Fatalf("expected a bounded model error with its HTTP status, got %d error bytes", len(fmt.Sprint(err)))
	}
}

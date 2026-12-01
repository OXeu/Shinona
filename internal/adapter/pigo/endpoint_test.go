package pigo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sky-valley/pi/ai"

	"github.com/OXeu/shinona/internal/run"
)

type completionTransport func(*http.Request) (*http.Response, error)

func (f completionTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func completionFixtureClient(handler http.Handler) *http.Client {
	return &http.Client{Transport: completionTransport(func(request *http.Request) (*http.Response, error) {
		if request.Body != nil {
			defer request.Body.Close()
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response.Result(), nil
	})}
}

func TestEndpointUsesPiMetadataOnlyForCatalogOrigin(t *testing.T) {
	const modelID = "gpt-4o"
	known := ai.GetModel(completionProvider, modelID)
	if known == nil || known.ContextWindow <= 0 {
		t.Fatal("Pi's built-in OpenAI model metadata is missing")
	}
	for _, fixture := range []struct {
		endpoint string
		usesPi   bool
	}{
		{known.BaseURL, true},
		{"https://API.OPENAI.COM:443/v1", true},
		{"https://api.openai.com:8443/v1", false},
		{"http://api.openai.com/v1", false},
		{"https://api.openai.com.proxy.example/v1", false},
	} {
		t.Run(fixture.endpoint, func(t *testing.T) {
			endpoint, err := NewEndpoint(fixture.endpoint, "fixture", nil)
			if err != nil {
				t.Fatal(err)
			}
			model := endpoint.Model(modelID)
			if model.BaseURL != fixture.endpoint || model.Api != ai.APIOpenAICompletions {
				t.Fatalf("the selected model changed the request routing: %+v", model)
			}
			if fixture.usesPi {
				if model.ContextWindow != known.ContextWindow || model.Name != known.Name {
					t.Fatalf("Pi model metadata was lost: %+v", model)
				}
			} else {
				var compat map[string]json.RawMessage
				if err := json.Unmarshal(model.Compat, &compat); err != nil ||
					string(compat["supportsDeveloperRole"]) != "false" || model.ContextWindow != 0 {
					t.Fatalf("custom endpoint inherited hosted model metadata: %+v, %v", model, err)
				}
			}
		})
	}
}

func TestAgentUsesStableProviderCacheRoutingPerConversation(t *testing.T) {
	t.Setenv("PI_CACHE_RETENTION", "short")
	keys := make(chan string, 1)
	client := &http.Client{Transport: completionTransport(func(request *http.Request) (*http.Response, error) {
		var payload struct {
			CacheKey string `json:"prompt_cache_key"`
		}
		defer request.Body.Close()
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			return nil, err
		}
		select {
		case keys <- payload.CacheKey:
		case <-request.Context().Done():
			return nil, request.Context().Err()
		}
		body := "data: {\"choices\":[{\"delta\":{\"content\":\"OK\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}},
			Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	endpoint, err := NewEndpoint("https://api.openai.com/v1", "fixture", client)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ask := func(owner, session, prompt string) string {
		t.Helper()
		input := run.Input{OwnerID: owner, SessionID: session, Prompt: prompt}
		result, err := runSteps(ctx, New(endpoint, "fixture", nil), input, &recordingWorkspace{})
		if err != nil || result.Output != "OK" {
			t.Fatalf("completion failed: %q, %v", result.Output, err)
		}
		select {
		case key := <-keys:
			return key
		default:
			t.Fatal("provider received no request")
			return ""
		}
	}
	first := ask("account-one", "conversation-one", "Start.")
	if len(first) != 64 || strings.Contains(first, "account-one") || strings.Contains(first, "conversation-one") {
		t.Fatalf("provider received an invalid opaque key: %q", first)
	}
	if next := ask("account-one", "conversation-one", "Continue."); next != first {
		t.Fatal("the same conversation did not reuse its routing key")
	}
	for _, identity := range [][2]string{{"account-one", "conversation-two"}, {"account-two", "conversation-one"}} {
		if key := ask(identity[0], identity[1], "Start."); key == "" || key == first {
			t.Fatalf("conversation %v did not receive an independent routing key", identity)
		}
	}
}

func TestCachedCatalogDoesNotWaitForModelDiscovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	release := make(chan struct{})
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		select {
		case <-release:
			_, _ = fmt.Fprint(w, `{"data":[{"id":"fixture-model","contextWindow":1000000}]}`)
		case <-ctx.Done():
		}
	}))
	defer server.Close()
	defer cancel()
	endpoint, err := NewEndpoint(server.URL, "fixture", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		models, loading := endpoint.CachedCatalog()
		if !loading || len(models) != 0 {
			t.Fatalf("cold catalog must return immediately while refreshing: %v, loading %t", models, loading)
		}
	}
	close(release)
	models, err := endpoint.Catalog(ctx, false)
	if err != nil || len(models) != 1 || models[0].ID != "fixture-model" {
		t.Fatalf("completed refresh: %v, %v", models, err)
	}
	cached, loading := endpoint.CachedCatalog()
	if loading || len(cached) != 1 || cached[0].ContextWindow != 1000000 || requests.Load() != 1 {
		t.Fatalf("cached catalog: %v, loading %t, requests %d", cached, loading, requests.Load())
	}
}

func TestCatalogReturnsCachedFailureForEmptyCatalog(t *testing.T) {
	var requests atomic.Int32
	failure := errors.New("catalog is unavailable")
	client := &http.Client{Transport: completionTransport(func(request *http.Request) (*http.Response, error) {
		requests.Add(1)
		return nil, failure
	})}
	endpoint, err := NewEndpoint("https://models.example.test/v1", "fixture", client)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if models, err := endpoint.Catalog(t.Context(), false); len(models) != 0 || !errors.Is(err, failure) {
			t.Fatalf("empty catalog returned %v, %v", models, err)
		}
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("expected one request during the negative cache window, got %d", got)
	}
}

func TestCompatibleEndpointCatalogAndComposerPayload(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	reportedUsage := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("model list request is missing its credential")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":[{"id":"default","context_length":1000000,"contextWindow":{}},`+
			`{"id":"vision","contextWindow":32000,"context_length":"32000"},{"id":"vision"}]}`)
	})
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("completion request is missing its credential")
		}
		var request struct {
			Model               string
			MaxTokens           *int   `json:"max_tokens"`
			MaxCompletionTokens *int   `json:"max_completion_tokens"`
			ReasoningEffort     string `json:"reasoning_effort"`
			Messages            json.RawMessage
			Tools               []struct {
				Function struct{ Name string }
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if request.MaxTokens != nil || request.MaxCompletionTokens != nil {
			t.Error("completion request must leave the token limit to the model endpoint")
		}
		time.Sleep(30 * time.Millisecond)
		if request.Model != "vision" || request.ReasoningEffort != "high" ||
			!strings.Contains(string(request.Messages), `"type":"image_url"`) ||
			len(request.Tools) != 1 || request.Tools[0].Function.Name != "read" {
			t.Errorf("composer options were not forwarded: %+v", request)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		const frame = `data: {"id":"one","object":"chat.completion.chunk","model":"vision",`
		_, _ = fmt.Fprint(w, frame+
			`"choices":[{"index":0,"delta":{"role":"assistant","content":"Image received."},"finish_reason":null}]}`+"\n\n"+
			frame+`"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\n"+
			frame+`"choices":[],"usage":{"prompt_tokens":125,"completion_tokens":6,"total_tokens":131}}`+"\n\n")
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
			return
		}
		select {
		case <-reportedUsage:
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		case <-ctx.Done():
			t.Error("usage-only chunk was not reported before the stream closed")
		}
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	httpClient := *server.Client()
	endpoint, err := NewEndpoint(server.URL+"/v1", "fixture", &httpClient)
	if err != nil {
		t.Fatal(err)
	}
	models, err := endpoint.Catalog(t.Context(), true)
	if err != nil || len(models) != 2 || models[0].ContextWindow != 1000000 || models[1].ID != "vision" || models[1].ContextWindow != 32000 {
		t.Fatalf("model discovery: %v, %v", models, err)
	}
	httpClient.Timeout = 10 * time.Millisecond
	var readings []run.ContextUsage
	result, err := runSteps(ctx, New(endpoint, "default", nil), run.Input{
		Payload: run.Payload{
			Options: run.Options{Model: "vision", Permission: run.ReadOnly, Thinking: "high"},
			Images:  []run.Image{{MediaType: "image/png", Data: "iVBORw0KGgo="}},
		},
		OnProgress: func(_ []run.TurnPart, usage run.ContextUsage) {
			if usage.Tokens == 0 || usage.Estimated || (len(readings) != 0 && readings[len(readings)-1] == usage) {
				return
			}
			readings = append(readings, usage)
			if usage == (run.ContextUsage{Tokens: 131, Window: 32000}) {
				close(reportedUsage)
			}
		},
	}, &recordingWorkspace{})
	if err != nil || result.Output != "Image received." || result.ContextTokens != 131 || result.ContextWindow != 32000 {
		t.Fatalf("completion: %+v, %v", result, err)
	}
	if len(readings) != 1 || readings[0] != (run.ContextUsage{Tokens: 131, Window: 32000}) {
		t.Fatalf("expected one provider-reported reading: %+v", readings)
	}
}

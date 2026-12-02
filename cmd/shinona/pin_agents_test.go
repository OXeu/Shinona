package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/OXeu/shinona/internal/adapter/a2a"
	"github.com/OXeu/shinona/internal/adapter/demo"
	"github.com/OXeu/shinona/internal/adapter/httpauth"
	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/adapter/notify"
	"github.com/OXeu/shinona/internal/adapter/rest"
	"github.com/OXeu/shinona/internal/adapter/schedule"
	"github.com/OXeu/shinona/internal/adapter/webhook"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/settings"
)

type pluginModelRequest struct {
	Tools []struct {
		Function struct{ Name string }
	}
	Messages []struct {
		Role    string
		Content json.RawMessage
	}
}

func TestPinAgentPluginToolSourceWiring(t *testing.T) {
	t.Setenv("SHINONA_WEBHOOK_ORIGIN", "")
	app, db, _ := settingsTestApp(t, nil)
	if app.webhookOrigin.String() != app.origin.String() {
		t.Fatal("webhook origin did not fall back to the web origin")
	}
	pins := app.pinAgentServices(t.Context(), db.PinAgents, nil, slog.New(slog.DiscardHandler))
	row, err := pins.Agents.Store.CreatePinAgent(t.Context(), pinagent.Agent{
		ID: "agent", OwnerID: "alice", SessionID: "pin-session", Name: "Automation",
		EnabledPlugins: []string{run.PluginA2A, run.PluginWebhook, run.PluginSchedule, run.PluginNotify},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Settings.SaveModelSettings(t.Context(), "alice", settings.Values{
		settings.ModelBaseURL: "https://models.example.test/v1",
		settings.ModelAPIKey:  "key",
		settings.ModelID:      "model",
	}); err != nil {
		t.Fatal(err)
	}
	requests := make(chan pluginModelRequest, 1)
	app.modelRuntime.client = &http.Client{Transport: modelTransport(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		var payload pluginModelRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			return nil, err
		}
		select {
		case requests <- payload:
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
		body := "data: {\"choices\":[{\"delta\":{\"content\":\"OK\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}},
			Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	resolved, err := app.resolveAgent(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := (demo.Provider{}).Acquire(t.Context(), sandbox.Spec{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		session     string
		options     run.Options
		wantTools   []string
		wantPrompts []string
	}{
		{"A2A and webhook", row.SessionID, run.Options{CustomTools: true, A2A: true, Webhook: true},
			[]string{"a2a_peers", "a2a_send", "webhook"}, []string{a2a.PromptSection(), webhook.PromptSection()}},
		{"only A2A", row.SessionID, run.Options{CustomTools: true, A2A: true},
			[]string{"a2a_peers", "a2a_send"}, []string{a2a.PromptSection()}},
		{"only webhook", row.SessionID, run.Options{CustomTools: true, Webhook: true}, []string{"webhook"}, []string{webhook.PromptSection()}},
		{"only schedule", row.SessionID, run.Options{Schedule: true}, []string{"schedule"}, []string{schedule.PromptSection()}},
		{"only notify", row.SessionID, run.Options{Notify: true}, []string{"notify"}, []string{notify.PromptSection()}},
		{"schedule and notify", row.SessionID, run.Options{Schedule: true, Notify: true},
			[]string{"schedule", "notify"}, []string{schedule.PromptSection(), notify.PromptSection()}},
		{"disabled", row.SessionID, run.Options{CustomTools: true}, nil, nil},
		{"ordinary session", "ordinary", run.Options{CustomTools: true, A2A: true, Webhook: true, Schedule: true, Notify: true}, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step, err := resolved.RunStep(t.Context(), run.Input{
				OwnerID: "alice", SessionID: tc.session, Prompt: "Test", Payload: run.Payload{Options: tc.options},
			}, workspace)
			if err != nil || step.Outcome != run.StepDone || step.Result.Output != "OK" {
				t.Fatalf("run with plugin tools: output %q, outcome %v, error %v", step.Result.Output, step.Outcome, err)
			}
			select {
			case payload := <-requests:
				tools := tc.wantTools
				if !tc.options.CustomTools {
					tools = append(slices.Clone(run.BuiltinTools), tools...)
				}
				checkPluginModelRequest(t, payload, tools, tc.wantPrompts)
			default:
				t.Fatal("model received no request")
			}
		})
	}
}

func checkPluginModelRequest(t *testing.T, payload pluginModelRequest, tools, sections []string) {
	t.Helper()
	var names []string
	for _, declaration := range payload.Tools {
		names = append(names, declaration.Function.Name)
	}
	if !slices.Equal(names, tools) {
		t.Errorf("model tools = %v, want %v", names, tools)
	}
	var prompt string
	for _, message := range payload.Messages {
		if message.Role == "system" || message.Role == "developer" {
			if err := json.Unmarshal(message.Content, &prompt); err != nil {
				t.Fatalf("decode system prompt: %v", err)
			}
		}
	}
	for _, section := range []string{a2a.PromptSection(), webhook.PromptSection(), schedule.PromptSection(), notify.PromptSection()} {
		if strings.Contains(prompt, section) != slices.Contains(sections, section) {
			t.Errorf("plugin prompt section has unexpected presence: %q", section)
		}
	}
	if len(sections) > 1 && !strings.Contains(prompt, strings.Join(sections, "\n\n")) {
		t.Error("model prompt did not contain the expected sections in order")
	}
}

func TestPinAgentMachineRoutesAndWebhookOrigin(t *testing.T) {
	const webOrigin = "https://shinona.example.test"
	const hookOrigin = "https://hooks.example.test:8443"
	t.Setenv("SHINONA_WEB_ORIGIN", webOrigin)
	t.Setenv("SHINONA_WEBHOOK_ORIGIN", hookOrigin)
	app, db, _ := settingsTestApp(t, nil)
	logger := slog.New(slog.DiscardHandler)
	resolve := func(context.Context, string, string) (run.Target, error) {
		return run.Target{Name: "demo", Provider: demo.Provider{}, ResolveAgent: func(context.Context, string) (run.Agent, error) {
			return demo.Agent{}, nil
		}}, nil
	}
	service := run.NewService(db.RunStores(), resolve, newUUIDString, &run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
	config := rest.DefaultConfig()
	config.PinAgents = app.pinAgentServices(t.Context(), db.PinAgents, service, logger)
	raw, hash := pinagent.GenerateToken("a2a_")
	agent, err := db.PinAgents.CreatePinAgent(t.Context(), pinagent.Agent{
		ID: "agent", OwnerID: "alice", SessionID: "pin-session", Name: "Automation",
		EnabledPlugins: []string{run.PluginA2A, run.PluginWebhook}, A2ATokenHash: hash,
	})
	if err != nil {
		t.Fatal(err)
	}
	hook, err := config.PinAgents.Webhooks.Create(t.Context(), agent.OwnerID, agent.ID, webhook.CreateInput{Name: "Events"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hook.URL, hookOrigin+"/api/pin-agents/hooks/") {
		t.Fatal("webhook URL did not use the configured origin")
	}
	authHandler := httpauth.NewWithConfig(auth.New(db.Accounts, newUUIDString),
		func() httpauth.Config { return httpauth.Config{} }, httpauth.DefaultLimits(), logger)
	router := newAPIRouter(t.Context(), service, app.restSettings(), authHandler, logger, config)
	handler := httpserver.AllowedHost(router, app.Host, app.webhookOrigin.Host)
	card, endpoint := config.PinAgents.A2A.AccessURLs(agent.ID)
	for _, tc := range []struct {
		method, target, auth, body string
		status                     int
	}{
		{http.MethodGet, card, "", "", http.StatusUnauthorized},
		{http.MethodGet, card, raw, "", http.StatusOK},
		{http.MethodPost, endpoint, raw, `{"jsonrpc":"2.0","method":"Unknown","id":1}`, http.StatusOK},
		{http.MethodPost, hook.URL, "", "event", http.StatusAccepted},
		{http.MethodPost, strings.Replace(hook.URL, hookOrigin, "https://other.example.test", 1), "", "event", http.StatusForbidden},
		{http.MethodGet, webOrigin + rest.Prefix + "/pin-agents", "", "", http.StatusUnauthorized},
	} {
		req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.target, strings.NewReader(tc.body))
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		if tc.auth != "" {
			req.Header.Set("Authorization", "Bearer "+tc.auth)
			req.Header.Set("Content-Type", "application/json")
		}
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != tc.status {
			t.Errorf("%s %s = %d, want %d", req.Method, req.URL.Path, resp.Code, tc.status)
		}
	}
}

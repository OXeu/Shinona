package rest

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/a2a"
	"github.com/OXeu/shinona/internal/adapter/httpauth"
	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/adapter/webhook"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

const pinRESTOrigin = "https://shinona.example.test"
const pinWebhookOrigin = "https://hooks.example.test"

type pinAgentRESTFixture struct {
	db     *sqlstore.Database
	router *gin.Engine
	a2a    *a2a.Service
	pins   *PinAgentServices
	tokens map[string]string
}

func newPinAgentRESTFixture(t *testing.T) pinAgentRESTFixture {
	t.Helper()
	db, err := sqlstore.Open(t.Context(), dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	newID := func() string { return uuid.New().String() }
	accounts := auth.New(db.Accounts, newID)
	tokens := make(map[string]string)
	for _, owner := range []string{"alice", "bob"} {
		identity := auth.Identity{Issuer: pinRESTOrigin, Subject: owner, Email: owner + "@example.test"}
		user, err := db.Accounts.OAuthUser(t.Context(), identity, owner)
		if err != nil {
			t.Fatal(err)
		}
		tokens[owner], err = accounts.StartOAuthSession(t.Context(), user, identity)
		if err != nil {
			t.Fatal(err)
		}
	}
	logger := slog.New(slog.DiscardHandler)
	service := fixtureService(db.RunStores())
	store := db.PinAgents
	agents := &a2a.Service{
		Agents: store, Peers: store, Tasks: store, Runner: service, Lifetime: t.Context(), Logger: logger,
		Origin: func() string { return pinRESTOrigin },
	}
	hooks := &webhook.Service{
		Agents: store, Webhooks: store, Submitter: service, Logger: logger, Origin: func() string { return pinWebhookOrigin },
	}
	router := gin.New()
	authHandler := httpauth.NewWithConfig(accounts, func() httpauth.Config { return httpauth.Config{} }, httpauth.DefaultLimits(), logger)
	config := DefaultConfig()
	config.PinAgents = &PinAgentServices{Agents: pinagent.Service{Store: store, NewID: newID}, A2A: agents, Webhooks: hooks}
	addAutomationRESTServices(t, config.PinAgents, store, service, logger)
	Register(router.Group(Prefix, authHandler.RequireGinUser), service, fixtureSettings(), logger, config)
	return pinAgentRESTFixture{db: db, router: router, a2a: agents, pins: config.PinAgents, tokens: tokens}
}

func (f pinAgentRESTFixture) request(
	t *testing.T, owner, method, path string, body any, status int, headers ...string,
) *httptest.ResponseRecorder {
	t.Helper()
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequestWithContext(t.Context(), method, pinRESTOrigin+Prefix+path, bytes.NewReader(data))
	if owner != "" {
		req.AddCookie(&http.Cookie{Name: "shinona_session", Value: f.tokens[owner]})
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	return serve(t, f.router, req, status)
}

func (f pinAgentRESTFixture) create(t *testing.T, input any) createdPinAgentResponse {
	t.Helper()
	return decode[createdPinAgentResponse](t, f.request(t, "alice", http.MethodPost, "/pin-agents", input, http.StatusCreated))
}

func TestPinAgentRESTLifecycle(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	checkCode(t, f.request(t, "", http.MethodGet, "/pin-agents", nil, http.StatusUnauthorized), "AUTH_REQUIRED")
	checkCode(t, f.request(t, "alice", http.MethodPost, "/pin-agents", map[string]string{"name": "Cross-site"},
		http.StatusForbidden, "Sec-Fetch-Site", "cross-site"), "CROSS_ORIGIN_REQUEST")
	created := f.create(t, map[string]string{"name": "Automation"})
	agent := created.PinAgent
	if created.Project != nil || agent.ID == "" || agent.SessionID == "" || agent.ProjectID != nil ||
		agent.Active || agent.Unread || agent.TurnCount != 0 ||
		!slices.Equal(agent.EnabledTools, run.BuiltinTools) || agent.EnabledPlugins == nil || len(agent.EnabledPlugins) != 0 ||
		agent.MCPServers == nil || len(agent.MCPServers) != 0 || !strings.HasPrefix(created.A2AToken, "a2a_") {
		t.Fatalf("unexpected Pin Agent defaults: %+v", agent)
	}
	path := "/pin-agents/" + agent.ID
	if agent.CardURL != pinRESTOrigin+"/api"+path+"/agent-card.json" || agent.A2AEndpointURL != pinRESTOrigin+"/api"+path+"/a2a" {
		t.Fatalf("unexpected A2A URLs: %+v", agent)
	}
	checkCode(t, f.request(t, "bob", http.MethodGet, path, nil, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	response := f.request(t, "alice", http.MethodGet, path, nil, http.StatusOK)
	fields := decode[map[string]map[string]json.RawMessage](t, response)["pinAgent"]
	if len(fields) != 18 || string(fields["projectId"]) != "null" || fields["ownerId"] != nil || fields["a2aTokenHash"] != nil ||
		strings.Contains(response.Body.String(), created.A2AToken) {
		t.Fatalf("unexpected Pin Agent response fields: %s", response.Body)
	}
	project := decode[projectResponse](t, f.request(t, "alice", http.MethodPost, "/projects",
		map[string]string{"name": "Automation project"}, http.StatusCreated))
	updated := decode[pinAgentEnvelope](t, f.request(t, "alice", http.MethodPatch, path, map[string]any{
		"name": "Updated", "description": "Workflow agent", "projectId": project.ID,
		"systemPrompt": "Handle reports", "model": "chosen-model", "thinking": "low",
		"enabledTools": []string{"read"}, "enabledPlugins": []string{"a2a", "webhook"}, "mcpServers": []string{"calendar"},
	}, http.StatusOK)).PinAgent
	if updated.Name != "Updated" || updated.Description != "Workflow agent" || updated.ProjectID == nil ||
		*updated.ProjectID != project.ID || updated.SystemPrompt != "Handle reports" || updated.Model != "chosen-model" ||
		updated.Thinking != "low" || !slices.Equal(updated.EnabledTools, []string{"read"}) ||
		!slices.Equal(updated.EnabledPlugins, []string{"a2a", "webhook"}) || !slices.Equal(updated.MCPServers, []string{"calendar"}) {
		t.Fatalf("unexpected updated Pin Agent: %+v", updated)
	}
	list := decode[pinAgentListResponse](t, f.request(t, "alice", http.MethodGet, "/pin-agents", nil, http.StatusOK))
	if len(list.PinAgents) != 1 || !reflect.DeepEqual(list.PinAgents[0], updated) {
		t.Fatalf("unexpected Pin Agent list: %+v", list)
	}
	cleared := decode[pinAgentEnvelope](t, f.request(t, "alice", http.MethodPatch, path,
		map[string]any{"projectId": nil}, http.StatusOK)).PinAgent
	if cleared.ProjectID != nil || cleared.SystemPrompt != updated.SystemPrompt {
		t.Fatalf("clearing the project changed unexpected fields: %+v", cleared)
	}
	regular := decode[sessionSummary](t, f.request(t, "alice", http.MethodPost, "/sessions", struct{}{}, http.StatusCreated))
	sessions := decode[sessionsResponse](t, f.request(t, "alice", http.MethodGet, "/sessions", nil, http.StatusOK))
	if len(sessions.Sessions) != 1 || sessions.Sessions[0].ID != regular.ID {
		t.Fatalf("Pin Agent session appeared in normal sessions: %+v", sessions)
	}
	rotated := decode[a2aTokenResponse](t,
		f.request(t, "alice", http.MethodPost, path+"/a2a/rotate-token", nil, http.StatusOK))
	stored, err := f.db.PinAgents.GetPinAgent(t.Context(), "alice", agent.ID)
	if err != nil || !strings.HasPrefix(rotated.A2AToken, "a2a_") || rotated.A2AToken == created.A2AToken ||
		stored.A2ATokenHash != pinagent.HashToken(rotated.A2AToken) ||
		rotated.CardURL != agent.CardURL || rotated.EndpointURL != agent.A2AEndpointURL {
		t.Fatalf("A2A token rotation returned incorrect credentials or URLs: %v", err)
	}
	f.request(t, "alice", http.MethodDelete, path, nil, http.StatusNoContent)
	checkCode(t, f.request(t, "alice", http.MethodGet, path, nil, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
}

func TestPinAgentRESTValidation(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	path := "/pin-agents/" + f.create(t, map[string]string{"name": "Agent"}).PinAgent.ID
	for _, input := range []map[string]any{
		{}, {"name": " "}, {"name": strings.Repeat("界", 81)},
		{"name": "Agent", "systemPrompt": strings.Repeat("界", 16_001)},
		{"name": "Agent", "enabledTools": []string{"unregistered"}},
		{"name": "Agent", "enabledPlugins": []string{"unregistered"}},
		{"name": "Agent", "mcpServers": []string{"duplicate", "duplicate"}},
	} {
		response := f.request(t, "alice", http.MethodPost, "/pin-agents", input, http.StatusBadRequest)
		checkCode(t, response, "PIN_AGENT_INVALID")
	}
	for _, invalid := range []map[string]any{
		{"name": "Agent", "thinking": "unsupported"},
		{"name": "Agent", "model": strings.Repeat("界", 86)},
	} {
		checkCode(t, f.request(t, "alice", http.MethodPost, "/pin-agents", invalid, http.StatusBadRequest), "PIN_AGENT_INVALID")
		checkCode(t, f.request(t, "alice", http.MethodPatch, path, invalid, http.StatusBadRequest), "PIN_AGENT_INVALID")
	}
}

func TestPinAgentRESTNormalizesComposerOptions(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	model := strings.Repeat("界", 85) + "m"
	created := f.create(t, map[string]any{
		"name": "Agent", "model": " " + model + " ", "thinking": "xhigh",
		"enabledPlugins": []string{"a2a", "webhook", "a2a"},
	}).PinAgent
	if created.Model != model || created.Thinking != "xhigh" || !slices.Equal(created.EnabledPlugins, []string{"a2a", "webhook"}) {
		t.Fatalf("unexpected created options: %+v", created)
	}
	updated := decode[pinAgentEnvelope](t, f.request(t, "alice", http.MethodPatch, "/pin-agents/"+created.ID, map[string]any{
		"model": " updated ", "thinking": "", "enabledPlugins": []string{"webhook", "webhook"},
	}, http.StatusOK)).PinAgent
	if updated.Model != "updated" || updated.Thinking != "" || !slices.Equal(updated.EnabledPlugins, []string{"webhook"}) {
		t.Fatalf("unexpected updated options: %+v", updated)
	}
}

type agentCardTransport func(*http.Request) (*http.Response, error)

func (f agentCardTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestA2APeerRESTLifecycle(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	const cardURL = "https://remote.example.test/agent-card.json"
	const card = `{"name":"External Agent","description":"Handles requests","url":"/rpc"}`
	var requests []string
	f.a2a.HTTPClient = &http.Client{Transport: agentCardTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.String() != cardURL {
			t.Fatalf("unexpected card request: %s %s", req.Method, req.URL)
		}
		requests = append(requests, req.Header.Get("Authorization"))
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(card))}, nil
	})}
	agent := f.create(t, map[string]any{"name": "Caller", "enabledPlugins": []string{"a2a"}}).PinAgent
	local := f.create(t, map[string]any{"name": "Local", "enabledPlugins": []string{"a2a"}}).PinAgent
	response := f.request(t, "alice", http.MethodPost, "/a2a/peers",
		map[string]string{"cardUrl": cardURL, "authToken": "first-peer-token"}, http.StatusCreated)
	peer := decode[a2aPeerResponse](t, response).Peer
	if peer.ID == "" || peer.Name != "External Agent" || !peer.Enabled || !peer.HasAuthToken ||
		peer.Endpoint != "https://remote.example.test/rpc" || strings.Contains(response.Body.String(), "first-peer-token") {
		t.Fatalf("unexpected peer response: %s", response.Body)
	}
	peers := decode[a2aPeersResponse](t, f.request(t, "alice", http.MethodGet, "/a2a/peers", nil, http.StatusOK)).Peers
	if len(peers) != 1 || peers[0].ID != peer.ID {
		t.Fatalf("unexpected peers: %+v", peers)
	}
	path := "/pin-agents/" + agent.ID + "/a2a/targets"
	targets := decode[a2aTargetsResponse](t, f.request(t, "alice", http.MethodGet, path, nil, http.StatusOK)).Targets
	if len(targets) != 2 || targets[0].Kind != "agent" || targets[0].ID != local.ID || targets[0].Enabled ||
		targets[1].Kind != "peer" || targets[1].ID != peer.ID || !targets[1].Enabled {
		t.Fatalf("unexpected targets: %+v", targets)
	}
	checkCode(t, f.request(t, "bob", http.MethodGet, path, nil, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	for _, enabled := range []bool{true, false} {
		res := f.request(t, "alice", http.MethodPut, path+"/"+local.ID, map[string]bool{"enabled": enabled}, http.StatusOK)
		targets = decode[a2aTargetsResponse](t, res).Targets
		if len(targets) != 2 || targets[0].ID != local.ID || targets[0].Enabled != enabled || !targets[1].Enabled {
			t.Fatalf("targets after toggling local target to %v: %+v", enabled, targets)
		}
	}
	enable := map[string]bool{"enabled": true}
	checkCode(t, f.request(t, "alice", http.MethodPut, path+"/"+agent.ID, enable, http.StatusBadRequest), "PIN_AGENT_INVALID")
	checkCode(t, f.request(t, "alice", http.MethodPut, path+"/missing", enable, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	checkCode(t, f.request(t, "alice", http.MethodPut, path+"/"+local.ID, struct{}{}, http.StatusBadRequest), "PIN_AGENT_INVALID")
	peerPath := "/a2a/peers/" + peer.ID
	updated := decode[a2aPeerResponse](t, f.request(t, "alice", http.MethodPatch, peerPath, map[string]any{
		"name": "Renamed", "enabled": false, "authToken": "second-peer-token", "refresh": true,
	}, http.StatusOK)).Peer
	if updated.Name != "Renamed" || updated.Enabled || !updated.HasAuthToken ||
		!slices.Equal(requests, []string{"Bearer first-peer-token", "Bearer second-peer-token"}) {
		t.Fatalf("unexpected refreshed peer: %+v (%d card requests)", updated, len(requests))
	}
	targets = decode[a2aTargetsResponse](t, f.request(t, "alice", http.MethodGet, path, nil, http.StatusOK)).Targets
	if len(targets) != 2 || targets[0].ID != local.ID || targets[0].Enabled || targets[1].ID != peer.ID || targets[1].Enabled {
		t.Fatalf("expected both disabled targets: %+v", targets)
	}
	f.request(t, "alice", http.MethodDelete, peerPath, nil, http.StatusNoContent)
	peers = decode[a2aPeersResponse](t, f.request(t, "alice", http.MethodGet, "/a2a/peers", nil, http.StatusOK)).Peers
	if peers == nil || len(peers) != 0 {
		t.Fatalf("unexpected peers after deletion: %+v", peers)
	}
}

func TestWebhookRESTLifecycle(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	agent := f.create(t, map[string]any{"name": "Webhooks", "enabledPlugins": []string{"webhook"}}).PinAgent
	path := "/pin-agents/" + agent.ID + "/webhooks"
	noSecret := f.request(t, "alice", http.MethodPost, path, map[string]string{"name": "Open hook"}, http.StatusCreated)
	if strings.Contains(noSecret.Body.String(), `"secret":`) {
		t.Fatalf("secret was included for a hook without a secret: %s", noSecret.Body)
	}
	unsecured := decode[issuedWebhookResponse](t, noSecret)
	f.request(t, "alice", http.MethodDelete, path+"/"+unsecured.Webhook.ID, nil, http.StatusNoContent)
	completePinTurn(t, f.db, agent.SessionID, run.Succeeded)
	issued := decode[issuedWebhookResponse](t, f.request(t, "alice", http.MethodPost, path, map[string]any{
		"name": "Incoming", "timeoutSeconds": 60, "maxCalls": 4, "secretMode": "hmac",
	}, http.StatusCreated))
	if issued.Secret == "" || !strings.HasPrefix(issued.URL, pinWebhookOrigin+"/api/pin-agents/hooks/whk_") ||
		issued.Webhook.MaxCalls != 4 || issued.Webhook.TimeoutSeconds != 60 || issued.Webhook.SecretMode != "hmac" {
		t.Fatal("webhook creation returned incorrect settings or credentials")
	}
	checkCode(t, f.request(t, "bob", http.MethodGet, path, nil, http.StatusNotFound), "PIN_AGENT_NOT_FOUND")
	listResponse := f.request(t, "alice", http.MethodGet, path, nil, http.StatusOK)
	hooks := decode[pinWebhooksResponse](t, listResponse).Webhooks
	if len(hooks) != 1 || hooks[0].ID != issued.Webhook.ID || strings.Contains(listResponse.Body.String(), issued.Secret) ||
		strings.Contains(listResponse.Body.String(), issued.URL) {
		t.Fatal("webhook list returned unexpected hooks or credentials")
	}
	hookPath := path + "/" + issued.Webhook.ID
	updated := decode[pinWebhookResponse](t, f.request(t, "alice", http.MethodPatch, hookPath, map[string]any{
		"name": "Updated hook", "timeoutSeconds": 0, "maxCalls": 0,
	}, http.StatusOK)).Webhook
	if updated.Name != "Updated hook" || updated.TimeoutSeconds != 0 || updated.MaxCalls != 0 || updated.ExpiresAt != nil {
		t.Fatalf("unexpected webhook update: %+v", updated)
	}
	rotated := decode[issuedWebhookResponse](t, f.request(t, "alice", http.MethodPost, hookPath+"/rotate", nil, http.StatusOK))
	if rotated.Webhook.ID != updated.ID || rotated.URL == issued.URL || rotated.Secret == "" || rotated.Secret == issued.Secret {
		t.Fatal("webhook rotation did not issue replacement credentials")
	}
	f.request(t, "alice", http.MethodDelete, hookPath, nil, http.StatusNoContent)
	turn := completePinTurn(t, f.db, agent.SessionID, run.Succeeded)
	message := run.FormatSystemMessageXML(turn.Payload.System, turn.Prompt)
	if !strings.HasPrefix(message, `<system-message type="webhook-destroyed"`) ||
		!strings.Contains(message, `reason="deleted"`) || !strings.Contains(message, `webhook_id="`+updated.ID+`"`) {
		t.Fatalf("unexpected webhook destruction notice: %s", message)
	}
	if got := publicTurn(turn).System; got == nil || got.Kind != "webhook-destroyed" || got.Reason != "deleted" {
		t.Fatalf("turn response lost webhook destruction metadata: %+v", got)
	}
}

func completePinTurn(t *testing.T, db *sqlstore.Database, sessionID string, status run.Status) run.Run {
	t.Helper()
	now := time.Now().UTC()
	turn, err := db.Conversations.ClaimStep(t.Context(), "", "test-worker", now, time.Hour)
	if err != nil || turn == nil || turn.SessionID != sessionID {
		t.Fatalf("claim Pin Agent turn: %+v, %v", turn, err)
	}
	if err := db.Conversations.CompleteStep(t.Context(), turn.ID, "test-worker", run.Completion{Status: status, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	return *turn
}

func TestPinAgentSessionTurnDefaults(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	agent := f.create(t, map[string]any{
		"name": "Automation", "systemPrompt": "Agent instructions", "model": "saved-model", "thinking": "low",
		"enabledTools": []string{"read"}, "enabledPlugins": []string{"arrow_js", "a2a", "webhook"}, "mcpServers": []string{"calendar"},
	}).PinAgent
	path := "/sessions/" + agent.SessionID + "/turns"
	f.request(t, "alice", http.MethodPost, path,
		map[string]any{"prompt": "run", "payload": map[string]string{"model": "overridden", "thinking": "high"}}, http.StatusAccepted)
	first := completePinTurn(t, f.db, agent.SessionID, run.Failed)
	want := run.Options{
		Model: "overridden", Thinking: "high", Permission: run.Workspace, CustomTools: true, SystemPrompt: "Agent instructions",
		Tools: []string{"read"}, MCPServers: []string{"calendar"}, ArrowJS: true, A2A: true, Webhook: true,
	}
	if got := first.Payload.Options; !reflect.DeepEqual(got, want) {
		t.Fatalf("submit options = %+v, want %+v", got, want)
	}
	f.request(t, "alice", http.MethodPatch, "/pin-agents/"+agent.ID,
		map[string]string{"systemPrompt": "Current instructions"}, http.StatusOK)
	f.request(t, "alice", http.MethodPost, path+"/"+first.ID+"/retry", map[string]any{
		"model": "retry-model", "options": map[string]any{"mcpServers": []string{}, "arrowJs": false, "a2a": false, "tools": []string{"bash"}},
	}, http.StatusAccepted)
	retry := completePinTurn(t, f.db, agent.SessionID, run.Succeeded)
	want.Model, want.Thinking, want.SystemPrompt = "retry-model", "low", "Current instructions"
	want.MCPServers, want.ArrowJS, want.A2A, want.Tools = nil, false, false, []string{"bash"}
	if got := retry.Payload.Options; !reflect.DeepEqual(got, want) {
		t.Fatalf("retry options = %+v, want %+v", got, want)
	}
}

func TestPinAgentQueueSteeringPreservesOptions(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	agent := f.create(t, map[string]any{
		"name": "Automation", "systemPrompt": "Agent instructions", "model": "saved-model", "thinking": "low",
		"enabledTools": []string{"read"}, "enabledPlugins": []string{"arrow_js", "a2a", "webhook"}, "mcpServers": []string{"calendar"},
	}).PinAgent
	path := "/sessions/" + agent.SessionID + "/turns"
	f.request(t, "alice", http.MethodPost, path, map[string]string{"prompt": "run"}, http.StatusAccepted)
	ctx, now := t.Context(), time.Now().UTC()
	store := f.db.Conversations
	active, err := store.ClaimStep(ctx, "", "test-worker", now, time.Hour)
	if err != nil || active == nil || active.SessionID != agent.SessionID {
		t.Fatalf("claim Pin Agent turn: %+v, %v", active, err)
	}
	message := run.SteeringMessage{ID: "steering", Text: "run later"}
	if err := store.EnqueueSteering(ctx, "alice", agent.SessionID, active.ID, message, now); err != nil {
		t.Fatal(err)
	}
	f.request(t, "alice", http.MethodPost, path+"/"+active.ID+"/steering/"+message.ID+"/queue",
		map[string]any{"options": map[string]string{"model": "queued-model"}}, http.StatusNoContent)
	completed := run.Completion{Status: run.Succeeded, UpdatedAt: time.Now().UTC()}
	if err := store.CompleteStep(ctx, active.ID, "test-worker", completed); err != nil {
		t.Fatal(err)
	}
	queued := completePinTurn(t, f.db, agent.SessionID, run.Succeeded)
	want := active.Payload.Options
	want.Model = "queued-model"
	if got := queued.Payload.Options; queued.Prompt != message.Text || !reflect.DeepEqual(got, want) {
		t.Fatalf("queued steering = %q with options %+v, want %q with options %+v", queued.Prompt, got, message.Text, want)
	}
}

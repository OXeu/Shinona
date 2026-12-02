package notify

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

func TestNotifyTool(t *testing.T) {
	s, store := testService(t)
	s.AllowPrivateEndpoints = true
	ctx := t.Context()
	agent, err := store.CreatePinAgent(ctx, pinagent.Agent{
		ID: "agent", OwnerID: testOwner, SessionID: "agent-session", Name: "Automation",
		EnabledPlugins: []string{run.PluginNotify},
	})
	if err != nil {
		t.Fatal(err)
	}

	const endpointSecret = "secret-in-url"
	var pushed atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { pushed.Add(1) }))
	defer server.Close()
	enabled, err := s.CreateChannel(ctx, testOwner, CreateChannelInput{
		Name: "ops", Kind: kindSlack, Endpoint: server.URL + "/" + endpointSecret, Secret: "signing-secret", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	createTestChannel(t, s, "disabled", server.URL, false)

	tools := s.Tools(testOwner, agent.ID, agent.SessionID)
	if len(tools) != 1 || tools[0].Name != "notify" {
		t.Fatalf("notify tool registration = %+v", tools)
	}
	execute := tools[0].Execute
	result, err := execute(ctx, map[string]any{"action": "list_channels"})
	var channels []toolChannel
	decodeErr := json.Unmarshal([]byte(result.Text), &channels, json.RejectUnknownMembers(true))
	if err != nil || decodeErr != nil || !slices.Equal(channels, []toolChannel{{ID: enabled.ID, Name: enabled.Name, Kind: enabled.Kind}}) {
		t.Fatalf("list_channels = %q, call error = %v, decode error = %v", result.Text, err, decodeErr)
	}
	if strings.Contains(result.Text, endpointSecret) || strings.Contains(result.Text, "signing-secret") {
		t.Fatal("tool listed channel credentials")
	}

	result, err = execute(ctx, map[string]any{
		"action": "send", "title": "Check completed", "body": "See report.", "severity": severityWarn, "channels": []any{"ops"},
	})
	var sent pinagent.Notification
	decodeErr = json.Unmarshal([]byte(result.Text), &sent)
	if err != nil || decodeErr != nil || sent.Title != "Check completed" || sent.DeliveryStatus != statusSent ||
		sent.Severity != severityWarn || sent.PinAgentID != agent.ID || sent.SessionID != agent.SessionID || pushed.Load() != 1 {
		t.Fatalf("send result = %+v, call error = %v, decode error = %v", sent, err, decodeErr)
	}

	callbacks := 0
	s.OnSilence = func(ctx context.Context, notice pinagent.Notification) error {
		callbacks++
		if notice.OwnerID != testOwner || notice.PinAgentID != agent.ID || notice.SessionID != agent.SessionID ||
			notice.Body != "No anomalies" {
			t.Errorf("silence callback got %+v", notice)
		}
		entries, err := s.ListNotifications(ctx, notice.OwnerID, false, 0)
		if err != nil || !slices.ContainsFunc(entries, func(n pinagent.Notification) bool {
			return n.ID == notice.ID && n.Silenced && n.Body == notice.Body
		}) {
			t.Errorf("audit entry is unavailable during the callback: %+v, %v", entries, err)
		}
		return nil
	}
	result, err = execute(ctx, map[string]any{"action": "silence", "reason": " No anomalies "})
	var silenced pinagent.Notification
	decodeErr = json.Unmarshal([]byte(result.Text), &silenced)
	if err != nil || decodeErr != nil || !silenced.Silenced || silenced.DeliveryStatus != statusSilenced ||
		silenced.Body != "No anomalies" || callbacks != 1 || pushed.Load() != 1 {
		t.Fatalf("silence result = %+v, callback calls = %d, call error = %v, decode error = %v", silenced, callbacks, err, decodeErr)
	}

	for _, input := range []map[string]any{
		{"action": "send", "title": "No body"}, {"action": "silence"}, {"action": "unknown"},
		{"action": "send", "title": "Invalid", "body": "Details", "severity": "emergency"},
		{"action": "list_channels", "extra": true},
	} {
		if _, err := execute(ctx, input); !errors.Is(err, pinagent.ErrInvalid) {
			t.Errorf("invalid arguments %+v yielded %v", input, err)
		}
	}
	if _, err := store.UpdatePinAgent(ctx, testOwner, agent.ID, pinagent.AgentDraft{EnabledPlugins: new([]string{})}); err != nil {
		t.Fatal(err)
	}
	if _, err := execute(ctx, map[string]any{"action": "list_channels"}); !errors.Is(err, pinagent.ErrDisabled) {
		t.Fatalf("disabled plugin error = %v", err)
	}
	if _, err := s.Tools(otherOwner, agent.ID, agent.SessionID)[0].Execute(ctx, map[string]any{"action": "list_channels"}); !errors.Is(
		err, pinagent.ErrNotFound,
	) {
		t.Fatalf("cross-owner tool error = %v", err)
	}
}

func TestPromptSection(t *testing.T) {
	prompt := PromptSection()
	for _, phrase := range []string{"list_channels", "send", "silence", "scheduled inspection"} {
		if !strings.Contains(prompt, phrase) {
			t.Errorf("notify prompt is missing %q", phrase)
		}
	}
}

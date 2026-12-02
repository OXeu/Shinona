package sessiontransfer_test

import (
	"reflect"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/OXeu/shinona/internal/adapter/sessiontransfer"
	"github.com/OXeu/shinona/internal/adapter/sessiontransfer/sessionpb"
	"github.com/OXeu/shinona/internal/run"
)

func TestSystemMessageWireRoundTrip(t *testing.T) {
	message := &run.SystemMessage{
		Kind: "webhook", Title: "title", Reason: "reason", Source: "source", WebhookID: "hook",
		WebhookName: "name", Caller: "caller", CallerAgentID: "agent", TaskID: "task", Method: "POST",
		Path: "/call", ContentType: "text/plain", CallCount: 1 << 35, MaxCalls: 1 << 36,
		ScheduleID: "schedule", ScheduleName: "Nightly", ScheduleRunID: "schedule-run",
		PathHops: []string{"server-side"},
	}
	item := run.Run{ID: "id", Prompt: "body", Payload: run.Payload{System: message}}
	encoded, err := proto.Marshal(sessiontransfer.Turn(item))
	if err != nil {
		t.Fatal(err)
	}
	var decoded sessionpb.Turn
	if err := proto.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	want := *message
	want.PathHops = nil
	if got := sessiontransfer.DecodeSystemMessage(decoded.System); !reflect.DeepEqual(got, &want) {
		t.Errorf("decoded system = %+v, want %+v", got, want)
	}
	if sessiontransfer.Turn(run.Run{}).System != nil || sessiontransfer.DecodeSystemMessage(nil) != nil {
		t.Fatal("ordinary turns acquired system metadata")
	}
}

func TestPinAgentOptionsWire(t *testing.T) {
	options := run.Options{
		Permission: run.Workspace, MCP: "legacy", ArrowJS: true, A2A: true, Webhook: true, Schedule: true, Notify: true,
		Tools: []string{"read", "write"}, CustomTools: true, SystemPrompt: "instructions",
	}
	encoded, err := proto.Marshal(sessiontransfer.RunOptions(&options))
	if err != nil {
		t.Fatal(err)
	}
	var got sessionpb.RunOptions
	if err := proto.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Schedule || !got.Notify {
		t.Errorf("missing automation options: %v", &got)
	}
	if !got.A2A || !got.Webhook || !got.CustomTools || !got.ArrowJs || got.SystemPrompt != options.SystemPrompt ||
		!slices.Equal(got.Tools, options.Tools) || !slices.Equal(got.McpServers, []string{"legacy"}) {
		t.Errorf("unexpected wire options: %v", &got)
	}
}

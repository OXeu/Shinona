package schedule

import (
	"encoding/json/v2"
	"errors"
	"strings"
	"testing"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

func TestScheduleToolActions(t *testing.T) {
	f := newFixture(t)
	tools := f.service.Tools(testOwner, f.agent.ID)
	if len(tools) != 1 || tools[0].Name != "schedule" || tools[0].Execute == nil {
		t.Fatalf("unexpected tools: %+v", tools)
	}
	tool := tools[0]
	var schema struct {
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(tool.Schema, &schema); err != nil || schema.Properties["action"] == nil {
		t.Fatalf("invalid tool schema: %+v, %v", schema, err)
	}

	var created pinagent.Schedule
	decodeToolResult(t, tool, map[string]any{
		"action": "create", "name": "Review", "prompt": "Review the report", "kind": "once",
		"run_at": "2026-06-01T10:00:00-03:00", "notify_mode": "silent", "notify_channels": []string{"team"},
	}, &created)
	if created.ID == "" || created.Name != "Review" || created.NotifyMode != "silent" || len(created.NotifyChannels) != 1 {
		t.Fatalf("created = %+v", created)
	}
	assertTime(t, created.RunAt, "2026-06-01T13:00:00Z")

	var listed []pinagent.Schedule
	decodeToolResult(t, tool, map[string]any{"action": "list"}, &listed)
	if len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("listed = %+v", listed)
	}

	var found pinagent.Schedule
	decodeToolResult(t, tool, map[string]any{"action": "get", "id": " " + created.ID}, &found)
	if found.ID != created.ID {
		t.Fatalf("get = %+v", found)
	}

	var updated pinagent.Schedule
	decodeToolResult(t, tool, map[string]any{
		"action": "update", "id": created.ID, "kind": "cron", "cron": "*/10 * * * *", "notify_channels": []any{},
	}, &updated)
	if updated.Kind != "cron" || updated.RunAt != nil || len(updated.NotifyChannels) != 0 {
		t.Fatalf("updated = %+v", updated)
	}
	assertTime(t, updated.NextRunAt, "2026-06-01T12:10:00Z")

	var paused, resumed pinagent.Schedule
	decodeToolResult(t, tool, map[string]any{"action": "pause", "id": created.ID}, &paused)
	decodeToolResult(t, tool, map[string]any{"action": "resume", "id": created.ID}, &resumed)
	if paused.Enabled || paused.NextRunAt != nil || !resumed.Enabled || resumed.NextRunAt == nil {
		t.Fatalf("pause = %+v, resume = %+v", paused, resumed)
	}

	record, err := f.service.RunNow(t.Context(), testOwner, f.agent.ID, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.service.Wait()
	var history []pinagent.ScheduleRun
	decodeToolResult(t, tool, map[string]any{"action": "runs", "id": created.ID, "limit": float64(1)}, &history)
	if len(history) != 1 || history[0].ID != record.ID || history[0].Status != "succeeded" {
		t.Fatalf("run history = %+v", history)
	}

	var deleted struct {
		ID      string `json:"id"`
		Deleted bool   `json:"deleted"`
	}
	decodeToolResult(t, tool, map[string]any{"action": "delete", "id": created.ID}, &deleted)
	if deleted.ID != created.ID || !deleted.Deleted {
		t.Fatalf("delete = %+v", deleted)
	}
	if _, err := tool.Execute(t.Context(), map[string]any{"action": "get", "id": created.ID}); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("get deleted schedule error = %v", err)
	}
}

func TestScheduleToolValidationAndPluginCheck(t *testing.T) {
	f := newFixture(t)
	tool := f.service.Tools(testOwner, f.agent.ID)[0]
	for _, args := range []map[string]any{
		{"action": "unknown"},
		{"action": "get", "id": " "},
		{"action": "create", "kind": "once", "delay_seconds": 2},
		{"action": "update", "id": "abc", "extra": true},
		{"action": "create", "delay_seconds": 1.5},
		{"action": "create", "run_at": "tomorrow"},
	} {
		if _, err := tool.Execute(t.Context(), args); !errors.Is(err, pinagent.ErrInvalid) {
			t.Errorf("schedule(%v) error = %v", args, err)
		}
	}

	f.setPlugins(t, []string{run.PluginNotify})
	if _, err := tool.Execute(t.Context(), map[string]any{"action": "list"}); !errors.Is(err, pinagent.ErrDisabled) {
		t.Fatalf("disabled schedule tool error = %v", err)
	}
	other := f.service.Tools("other", f.agent.ID)[0]
	if _, err := other.Execute(t.Context(), map[string]any{"action": "list"}); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("cross-owner tool error = %v", err)
	}
	if prompt := PromptSection(); !strings.Contains(prompt, `<system-message type="schedule">`) || !strings.Contains(prompt, "one-shot") {
		t.Errorf("unexpected prompt: %s", prompt)
	}
}

func decodeToolResult(t *testing.T, tool run.Tool, args map[string]any, dest any) {
	t.Helper()
	result, err := tool.Execute(t.Context(), args)
	if err != nil || result.IsError {
		t.Fatalf("schedule(%v) = %+v, %v", args, result, err)
	}
	if err := json.Unmarshal([]byte(result.Text), dest); err != nil {
		t.Fatalf("decode schedule response %q: %v", result.Text, err)
	}
}

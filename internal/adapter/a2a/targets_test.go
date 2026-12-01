package a2a

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/OXeu/shinona/internal/pinagent"
)

func TestLocalTargetToggleControlsDiscoveryAndSend(t *testing.T) {
	ctx := t.Context()
	service, store, runner := newTestService(t)
	tools := service.Tools(account, "caller")
	args := map[string]any{"target_kind": "agent", "target_id": "target", "text": "ping"}

	assertDisabled := func() {
		t.Helper()
		targets, err := service.ListTargets(ctx, account, "caller")
		if err != nil || len(targets) != 1 || targets[0].ID != "target" || targets[0].Enabled {
			t.Fatalf("management targets with switch off: %+v (%v)", targets, err)
		}
		value, err := tools[0].Execute(ctx, nil)
		if err != nil || value.Text != "[]" {
			t.Fatalf("discovery with switch off: %s (%v)", value.Text, err)
		}
		if _, err := tools[1].Execute(ctx, args); !errors.Is(err, pinagent.ErrDisabled) {
			t.Fatalf("send with switch off: %v", err)
		}
		if len(runner.submitted) != 0 {
			t.Fatal("blocked send submitted a turn")
		}
	}

	assertDisabled()
	tasks, err := store.ListA2ATasks(ctx, account, "caller", 10)
	if err != nil || len(tasks) != 0 {
		t.Fatalf("tasks after blocked send: %+v (%v)", tasks, err)
	}

	setTestTarget(t, service, true)
	value, err := tools[0].Execute(ctx, nil)
	var discovered []Target
	if err != nil || json.Unmarshal([]byte(value.Text), &discovered) != nil || len(discovered) != 1 ||
		discovered[0].ID != "target" || !discovered[0].Enabled {
		t.Fatalf("discovery with switch on: %s (%v)", value.Text, err)
	}
	if reverse, err := service.DiscoverTargets(ctx, account, "target"); err != nil || len(reverse) != 0 {
		t.Fatalf("discovery in the opposite direction: %+v (%v)", reverse, err)
	}
	if receipt := executeSendTool(t, tools[1], args); receipt.State != "replied" {
		t.Fatalf("send with switch on: %+v", receipt)
	}
	nextSubmission(t, runner)

	setTestTarget(t, service, false)
	assertDisabled()
}

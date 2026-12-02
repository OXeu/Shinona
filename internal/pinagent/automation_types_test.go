package pinagent

import (
	"encoding/json/v2"
	"testing"

	"github.com/OXeu/shinona/internal/run"
)

func TestAutomationPluginsRunOptions(t *testing.T) {
	agent := Agent{EnabledPlugins: []string{run.PluginSchedule}}
	if options := agent.RunOptions(); !options.Schedule || options.Notify {
		t.Errorf("schedule-only options: %+v", options)
	}
	agent.EnabledPlugins = []string{run.PluginNotify}
	if options := agent.RunOptions(); options.Schedule || !options.Notify {
		t.Errorf("notification-only options: %+v", options)
	}
}

func TestNotificationChannelSecretIsRedacted(t *testing.T) {
	data, err := json.Marshal(NotificationChannel{Secret: "private-token", HasSecret: true})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, value := range fields {
		if value == "private-token" {
			t.Fatalf("channel disclosed its secret: %s", data)
		}
	}
	if fields["hasSecret"] != true {
		t.Errorf("channel did not disclose whether its secret is set: %s", data)
	}
}

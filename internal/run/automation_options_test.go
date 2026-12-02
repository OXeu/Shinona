package run

import (
	"encoding/json/v2"
	"slices"
	"testing"
)

func TestAutomationOptionsJSON(t *testing.T) {
	for _, plugin := range []string{PluginSchedule, PluginNotify} {
		if !slices.Contains(BuiltinPlugins, plugin) {
			t.Errorf("missing built-in plugin %q", plugin)
		}
	}
	for _, options := range []Options{{}, {Schedule: true, Notify: true}} {
		data, err := json.Marshal(options)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"schedule", "notify"} {
			value, present := fields[name]
			if present != options.Schedule || (present && value != true) {
				t.Errorf("%s = %v, present = %t in %s", name, value, present, data)
			}
		}
	}
}

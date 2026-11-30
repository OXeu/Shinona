package main

import (
	"slices"
	"testing"

	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/settings"
	"github.com/OXeu/shinona/internal/timing"
)

func TestSandboxPoliciesUseSSHAvailabilityWithoutLoadingCredentials(t *testing.T) {
	app, db, _ := settingsTestApp(t, nil)
	t.Cleanup(func() { _ = app.Close() })
	ctx := t.Context()
	if err := db.Settings.SaveSSHServer(ctx, "alice", settings.SSHServer{
		SSHServerInfo: settings.SSHServerInfo{ID: "server", Name: "Personal", Address: "server.example.test:22"},
		PrivateKey:    "a key that would fail if parsed",
	}, true); err != nil {
		t.Fatal(err)
	}

	check := func(owner string, saved *bool, want []sandbox.Policy, queries int) {
		t.Helper()
		traced, recorder := timing.WithRecorder(ctx)
		policies, err := app.ResolveSandboxPolicies(traced, owner, saved)
		if err != nil || !slices.Equal(policies, want) {
			t.Fatalf("policies for %s = %v, %v, want %v", owner, policies, err, want)
		}
		calls := 0
		for _, metric := range recorder.Metrics() {
			calls += metric.Calls
		}
		if calls != queries {
			t.Fatalf("policy lookup used %d queries, want %d: %+v", calls, queries, recorder.Metrics())
		}
	}

	shared := []sandbox.Policy{sandbox.Shared}
	check("alice", nil, shared, 1)
	check("bob", nil, nil, 1)
	check("alice", new(true), shared, 0)
	check("bob", new(false), nil, 0)

	if _, err := app.Update(ctx, []settings.Change{{Key: settings.E2BAPIKey, Value: new("fixture-key")}}); err != nil {
		t.Fatal(err)
	}
	check("bob", nil, shared, 0)
	check("bob", new(false), shared, 0)
}

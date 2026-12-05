//go:build !nosqlite

package main

import (
	"strings"
	"testing"
	"time"
)

func TestEnvironmentEmptyVariableOverridesDotEnv(t *testing.T) {
	const key = "SHINONA_TEST_EMPTY_ENVIRONMENT_OVERRIDE"
	values := environment{key: "from .env"}
	t.Setenv(key, "")
	if value, ok := values.lookup(key); value != "" || !ok {
		t.Fatalf("explicit empty override = %q, %t", value, ok)
	}
}

func TestAPICacheBudgetsUseMiBAndAcceptZero(t *testing.T) {
	const responses = "SHINONA_TRANSCRIPT_RESPONSE_CACHE_MIB"
	const turns = "SHINONA_TRANSCRIPT_TURN_CACHE_MIB"
	const lists = "SHINONA_SESSION_LIST_CACHE_MIB"
	unsetTestEnv(t, responses)
	unsetTestEnv(t, turns)
	unsetTestEnv(t, lists)
	config := environment{responses: "0", turns: "7", lists: "3"}
	got, err := apiConfig(config)
	if err != nil || got.Transcript.ResponseCacheBytes != 0 || got.Transcript.TurnCacheBytes != 7<<20 || got.SessionListCacheBytes != 3<<20 {
		t.Fatalf("configured API cache budgets = %+v, %v", got, err)
	}
	t.Setenv(lists, "0")
	if got, err := apiConfig(config); err != nil || got.SessionListCacheBytes != 0 {
		t.Fatalf("zero session-list cache budget = %+v, %v", got, err)
	}
	t.Setenv(lists, "-1")
	if _, err := apiConfig(config); err == nil || !strings.Contains(err.Error(), lists) {
		t.Fatalf("negative session-list cache budget returned %v", err)
	}
	unsetTestEnv(t, lists)
	t.Setenv(turns, "513")
	if _, err := apiConfig(config); err == nil || !strings.Contains(err.Error(), turns) {
		t.Fatalf("oversized turn cache returned %v", err)
	}
	t.Setenv("SHINONA_SQLITE_TRANSCRIPT_CACHE_MIB", "-1")
	if _, err := openDatabase(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "SHINONA_SQLITE_TRANSCRIPT_CACHE_MIB") {
		t.Fatalf("negative SQLite transcript cache returned %v", err)
	}
}

func TestOpenDatabaseRejectsInvalidReadConnections(t *testing.T) {
	const readers = "SHINONA_SQLITE_READ_CONNECTIONS"
	t.Setenv("SHINONA_DATABASE", ":memory:")
	unsetTestEnv(t, readers)
	repo, err := openDatabase(t.Context(), environment{readers: "3"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })

	t.Setenv(readers, "0")
	_, err = openDatabase(t.Context(), environment{readers: "3"})
	if err == nil || !strings.Contains(err.Error(), readers) {
		t.Fatalf("opening with invalid read connections returned %v", err)
	}
}

func TestConfiguredSteps(t *testing.T) {
	const leaseTTL = "SHINONA_STEP_LEASE_TTL"
	const budget = "SHINONA_STEP_BUDGET"
	unsetTestEnv(t, leaseTTL)
	unsetTestEnv(t, budget)

	defaults := stepSettings{leaseTTL: 45 * time.Second}
	if got, err := configuredSteps(nil); err != nil || got != defaults {
		t.Fatalf("default step settings = %+v, %v", got, err)
	}
	config := environment{leaseTTL: " 30s ", budget: "2m"}
	overrides := stepSettings{leaseTTL: 30 * time.Second, budget: 2 * time.Minute}
	if got, err := configuredSteps(config); err != nil || got != overrides {
		t.Fatalf("overridden step settings = %+v, %v", got, err)
	}
	t.Setenv(budget, "0")
	if got, err := configuredSteps(config); err != nil || got.leaseTTL != 30*time.Second || got.budget != 0 {
		t.Fatalf("step settings with disabled budget = %+v, %v", got, err)
	}

	for _, invalid := range []struct {
		key   string
		value string
	}{
		{leaseTTL, "0"},
		{leaseTTL, "-1s"},
		{leaseTTL, "bad"},
		{budget, "-1s"},
		{budget, "bad"},
	} {
		t.Run(invalid.key+"/"+invalid.value, func(t *testing.T) {
			t.Setenv(invalid.key, invalid.value)
			if _, err := configuredSteps(config); err == nil || !strings.Contains(err.Error(), invalid.key) {
				t.Fatalf("configuredSteps with %s=%q returned %v", invalid.key, invalid.value, err)
			}
		})
	}
}

func TestWorkspaceTimeoutsReadStartupOverrides(t *testing.T) {
	const operation = "SHINONA_WORKSPACE_OPERATION_TIMEOUT_SECONDS"
	const lifecycle = "SHINONA_PROJECT_SANDBOX_TIMEOUT_SECONDS"
	const cleanup = "SHINONA_WORKSPACE_CLEANUP_TIMEOUT_SECONDS"
	unsetTestEnv(t, operation)
	t.Setenv(lifecycle, "150")
	unsetTestEnv(t, cleanup)
	config := environment{operation: "30", cleanup: "8"}
	limits, err := workspaceTimeouts(config)
	if err != nil || limits.Operation != 30*time.Second || limits.Lifecycle != 150*time.Second || limits.Cleanup != 8*time.Second {
		t.Fatalf("configured workspace timeouts = %+v, %v", limits, err)
	}
	t.Setenv(cleanup, "0")
	if _, err := workspaceTimeouts(config); err == nil {
		t.Fatal("accepted a zero workspace cleanup timeout")
	}
}

func TestAuthLimitsReadStartupOverrides(t *testing.T) {
	const rateKey = "SHINONA_AUTH_RATE_LIMIT_ENTRIES"
	unsetTestEnv(t, rateKey)
	config := environment{rateKey: "2048"}
	t.Setenv(rateKey, "4096")
	limits, err := authLimits(config)
	if err != nil || limits.RateLimitEntries != 4096 {
		t.Fatalf("configured authentication limits = %+v, %v", limits, err)
	}
	t.Setenv(rateKey, "0")
	if _, err := authLimits(config); err == nil {
		t.Fatal("accepted a zero-size rate limiter")
	}
}

func TestWebOrigin(t *testing.T) {
	for _, tc := range []struct {
		origin string
		valid  bool
	}{
		{"http://127.0.0.1:5174", true},
		{"http://localhost:5174", true},
		{"http://192.168.50.10:5174", true},
		{"http://[fd00::1]:5174", true},
		{"https://shinona.example.test", true},
		{"http://0.0.0.0:5174", false},
		{"http://8.8.8.8:5174", false},
		{"http://shinona.example.test", false},
		{"http://192.168.50.10:5174/settings", false},
	} {
		t.Run(tc.origin, func(t *testing.T) {
			if _, err := webOrigin(tc.origin); (err == nil) != tc.valid {
				t.Fatalf("webOrigin(%q): %v, want valid %t", tc.origin, err, tc.valid)
			}
		})
	}
}

func TestListenAddressAcceptsAnyHostAndRequiresAPort(t *testing.T) {
	for _, address := range []string{"0.0.0.0:9000", "127.0.0.1:8780", "[::]:9000", "192.168.1.20:5174"} {
		accepted, err := listenAddress(environment{"SHINONA_ADDR": address})
		if err != nil || accepted != address {
			t.Fatalf("listenAddress(%q) = %q, %v", address, accepted, err)
		}
	}
	for _, address := range []string{"127.0.0.1", "0.0.0.0:", "::"} {
		if _, err := listenAddress(environment{"SHINONA_ADDR": address}); err == nil {
			t.Fatalf("listenAddress(%q) accepted a missing port", address)
		}
	}
	if fallback, err := listenAddress(environment{}); err != nil || fallback != "127.0.0.1:8780" {
		t.Fatalf("default address = %q, %v", fallback, err)
	}
}

func TestConfiguredToolOutputLimit(t *testing.T) {
	const key = "SHINONA_TOOL_OUTPUT_THRESHOLD_BYTES"
	unsetTestEnv(t, key)
	if got, err := configuredToolOutputLimit(nil); err != nil || got != 16384 {
		t.Fatalf("default tool output limit = %d, %v", got, err)
	}
	config := environment{key: "32768"}
	if got, err := configuredToolOutputLimit(config); err != nil || got != 32768 {
		t.Fatalf("configured tool output limit = %d, %v", got, err)
	}
	for _, raw := range []string{"1024", "262144"} {
		t.Setenv(key, raw)
		if _, err := configuredToolOutputLimit(config); err != nil {
			t.Fatalf("valid limit %q rejected: %v", raw, err)
		}
	}
	for _, raw := range []string{"1023", "262145", "bad", ""} {
		t.Setenv(key, raw)
		if _, err := configuredToolOutputLimit(config); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatalf("invalid limit %q returned %v", raw, err)
		}
	}
}

package main

import (
	"errors"
	"strings"
	"time"

	"github.com/OXeu/shinona/internal/run"
)

type stepSettings struct {
	leaseTTL time.Duration
	budget   time.Duration
}

func configuredSteps(e environment) (stepSettings, error) {
	settings := stepSettings{leaseTTL: 45 * time.Second}
	if value, ok := e.lookup("SHINONA_STEP_LEASE_TTL"); ok {
		ttl, err := time.ParseDuration(strings.TrimSpace(value))
		if err != nil || ttl <= 0 {
			return stepSettings{}, errors.New("SHINONA_STEP_LEASE_TTL must be a positive duration")
		}
		settings.leaseTTL = ttl
	}
	if value, ok := e.lookup("SHINONA_STEP_BUDGET"); ok {
		budget, err := time.ParseDuration(strings.TrimSpace(value))
		if err != nil || budget < 0 {
			return stepSettings{}, errors.New("SHINONA_STEP_BUDGET must be a nonnegative duration")
		}
		settings.budget = budget
	}
	return settings, nil
}

func workspaceTimeouts(e environment) (run.WorkspaceTimeouts, error) {
	limits := run.DefaultWorkspaceTimeouts()
	for _, option := range []struct {
		key     string
		timeout *time.Duration
		maximum int
	}{
		{"SHINONA_WORKSPACE_OPERATION_TIMEOUT_SECONDS", &limits.Operation, 600},
		{"SHINONA_PROJECT_SANDBOX_TIMEOUT_SECONDS", &limits.Lifecycle, 900},
		{"SHINONA_WORKSPACE_CLEANUP_TIMEOUT_SECONDS", &limits.Cleanup, 60},
	} {
		seconds, err := e.boundedInt(option.key, int(*option.timeout/time.Second), 1, option.maximum)
		if err != nil {
			return run.WorkspaceTimeouts{}, err
		}
		*option.timeout = time.Duration(seconds) * time.Second
	}
	return limits, nil
}

package run

import (
	"context"
	"slices"

	"github.com/OXeu/shinona/internal/sandbox"
)

// ResolveSandboxPolicies uses the transcript snapshot's SSH availability when
// supplied. Other callers let the resolver look it up if needed.
type ResolveSandboxPolicies func(ctx context.Context, owner string, hasPersonalSSH *bool) ([]sandbox.Policy, error)

// SetSandboxPolicyResolver configures lightweight policy resolution before serving requests.
func (s *Service) SetSandboxPolicyResolver(resolve ResolveSandboxPolicies) {
	s.resolvePolicies = resolve
}

func (s *Service) sandboxPolicies(ctx context.Context, owner string, hasPersonalSSH *bool) ([]sandbox.Policy, error) {
	if s.resolvePolicies != nil {
		return s.resolvePolicies(ctx, owner, hasPersonalSSH)
	}
	target, err := s.resolve(ctx, owner, "")
	if err != nil {
		return nil, err
	}
	return target.Policies(owner), nil
}

func (s *Service) Settings(ctx context.Context, owner string) (Settings, error) {
	return s.TranscriptSettings(ctx, owner, nil)
}

func (s *Service) TranscriptSettings(ctx context.Context, owner string, state *TranscriptSyncState) (Settings, error) {
	var saved *sandbox.Policy
	var hasPersonalSSH *bool
	if state != nil {
		saved, hasPersonalSSH = &state.SavedPolicy, &state.HasPersonalSSH
	}
	available, err := s.sandboxPolicies(ctx, owner, hasPersonalSSH)
	if err != nil {
		return Settings{}, err
	}
	return s.settingsForPolicies(ctx, owner, available, saved)
}

func (s *Service) settingsForPolicies(ctx context.Context, owner string,
	available []sandbox.Policy, saved *sandbox.Policy,
) (Settings, error) {
	settings := Settings{Available: available}
	if len(available) == 0 {
		return settings, nil
	}
	if saved == nil {
		var err error
		settings.Selected, err = s.stores.Preferences.Policy(ctx, owner)
		if err != nil {
			return Settings{}, err
		}
	} else {
		settings.Selected = *saved
	}
	if !slices.Contains(available, settings.Selected) {
		settings.Selected = available[0]
	}
	return settings, nil
}

func (s *Service) SetPolicy(ctx context.Context, owner string, choice sandbox.Policy) (Settings, error) {
	available, err := s.sandboxPolicies(ctx, owner, nil)
	if err != nil {
		return Settings{}, err
	}
	if !slices.Contains(available, choice) {
		return Settings{}, ErrPolicy
	}
	if err := s.stores.Preferences.SetPolicy(ctx, owner, choice); err != nil {
		return Settings{}, err
	}
	return Settings{Available: available, Selected: choice}, nil
}

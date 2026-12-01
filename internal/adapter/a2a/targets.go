package a2a

import (
	"context"
	"errors"
	"slices"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

type Target struct {
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	CardURL     string `json:"cardUrl"`
	Endpoint    string `json:"endpoint"`
	Enabled     bool   `json:"enabled"`
}

func (s *Service) targetStore() (pinagent.TargetStore, error) {
	if s.Targets != nil {
		return s.Targets, nil
	}
	if store, ok := s.Agents.(pinagent.TargetStore); ok {
		return store, nil
	}
	return nil, errors.New("A2A target store is unavailable")
}

func (s *Service) SetTargetAgent(ctx context.Context, owner, sourceAgentID, targetAgentID string, enabled bool) error {
	if sourceAgentID == targetAgentID {
		return pinagent.ErrInvalid
	}
	store, err := s.targetStore()
	if err != nil {
		return err
	}
	return store.SetA2ATargetAgent(ctx, owner, sourceAgentID, targetAgentID, enabled)
}

func (s *Service) ListTargets(ctx context.Context, owner, pinAgentID string) ([]Target, error) {
	if _, err := s.Agents.GetPinAgent(ctx, owner, pinAgentID); err != nil {
		return nil, err
	}
	store, err := s.targetStore()
	if err != nil {
		return nil, err
	}
	enabledIDs, err := store.ListA2ATargetAgentIDs(ctx, owner, pinAgentID)
	if err != nil {
		return nil, err
	}
	agents, err := s.Agents.ListPinAgents(ctx, owner)
	if err != nil {
		return nil, err
	}
	peers, err := s.ListPeers(ctx, owner)
	if err != nil {
		return nil, err
	}
	targets := make([]Target, 0, len(agents)+len(peers))
	for _, agent := range agents {
		if agent.ID != pinAgentID && agent.HasPlugin(run.PluginA2A) {
			cardURL, endpoint := s.AccessURLs(agent.ID)
			targets = append(targets, Target{
				Kind: "agent", ID: agent.ID, Name: agent.Name, Description: agent.Description,
				CardURL: cardURL, Endpoint: endpoint, Enabled: slices.Contains(enabledIDs, agent.ID),
			})
		}
	}
	for _, peer := range peers {
		targets = append(targets, Target{
			Kind: "peer", ID: peer.ID, Name: peer.Name, Description: peer.Description,
			CardURL: peer.CardURL, Endpoint: peer.Endpoint, Enabled: peer.Enabled,
		})
	}
	return targets, nil
}

func (s *Service) DiscoverTargets(ctx context.Context, owner, pinAgentID string) ([]Target, error) {
	targets, err := s.ListTargets(ctx, owner, pinAgentID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(targets, func(target Target) bool { return !target.Enabled }), nil
}

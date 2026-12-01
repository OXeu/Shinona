package a2a

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/google/uuid"

	"github.com/OXeu/shinona/internal/pinagent"
)

func (s *Service) AddPeerFromCardURL(ctx context.Context, owner, cardURL, authToken, customName string) (pinagent.A2APeer, error) {
	peer := pinagent.A2APeer{
		ID: uuid.NewString(), OwnerID: owner, CardURL: strings.TrimSpace(cardURL),
		Name: strings.TrimSpace(customName), AuthToken: strings.TrimSpace(authToken), Enabled: true,
	}
	if err := s.refreshPeer(ctx, &peer); err != nil {
		return pinagent.A2APeer{}, err
	}
	peer.HasAuthToken = peer.AuthToken != ""
	return s.Peers.CreateA2APeer(ctx, peer)
}

func (s *Service) RefreshPeer(ctx context.Context, owner, peerID string) (pinagent.A2APeer, error) {
	return s.UpdatePeer(ctx, owner, peerID, nil, nil, nil, true)
}

func (s *Service) UpdatePeer(
	ctx context.Context, owner, peerID string, name *string, enabled *bool, authToken *string, refresh bool,
) (pinagent.A2APeer, error) {
	peer, err := s.Peers.GetA2APeer(ctx, owner, peerID)
	if err != nil {
		return pinagent.A2APeer{}, err
	}
	if name != nil {
		peer.Name = strings.TrimSpace(*name)
		if peer.Name == "" && !refresh {
			return pinagent.A2APeer{}, fmt.Errorf("%w: peer name is empty", pinagent.ErrInvalid)
		}
	}
	if enabled != nil {
		peer.Enabled = *enabled
	}
	if authToken != nil {
		peer.AuthToken = strings.TrimSpace(*authToken)
	}
	if refresh {
		if err := s.refreshPeer(ctx, &peer); err != nil {
			// Preserve the currently configured peer if fetching new settings fails.
			saved, readErr := s.Peers.GetA2APeer(ctx, owner, peerID)
			if readErr != nil {
				return pinagent.A2APeer{}, errors.Join(err, readErr)
			}
			saved.LastError = err.Error()
			updated, writeErr := s.Peers.UpdateA2APeer(ctx, saved)
			return updated, errors.Join(err, writeErr)
		}
	}
	peer.HasAuthToken = peer.AuthToken != ""
	return s.Peers.UpdateA2APeer(ctx, peer)
}

func (s *Service) refreshPeer(ctx context.Context, peer *pinagent.A2APeer) error {
	card, endpoint, err := s.FetchAgentCard(ctx, peer.CardURL, peer.AuthToken)
	if err != nil {
		return err
	}
	peer.Name = cmp.Or(peer.Name, cardName(card, peer.CardURL))
	peer.Description = card.Description
	peer.Endpoint = endpoint
	peer.LastError = ""
	return nil
}

func cardName(card AgentCard, cardURL string) string {
	address, _ := url.Parse(cardURL) // The card URL was already validated.
	return cmp.Or(strings.TrimSpace(card.Name), address.Hostname())
}

func (s *Service) DeletePeer(ctx context.Context, owner, peerID string) error {
	return s.Peers.DeleteA2APeer(ctx, owner, peerID)
}

func (s *Service) ListPeers(ctx context.Context, owner string) ([]pinagent.A2APeer, error) {
	return s.Peers.ListA2APeers(ctx, owner)
}

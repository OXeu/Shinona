package sqlstore

import (
	"context"
	"time"

	"github.com/OXeu/shinona/internal/pinagent"
)

type a2aPeerRow struct {
	ID           string `gorm:"primaryKey"`
	OwnerID      string
	Name         string
	Description  string
	CardURL      string
	Endpoint     string
	AuthToken    string
	HasAuthToken bool `gorm:"-"`
	Enabled      bool
	LastError    string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (a2aPeerRow) TableName() string { return "pin_agent_a2a_peers" }

func (p a2aPeerRow) peer() pinagent.A2APeer {
	peer := pinagent.A2APeer(p)
	peer.HasAuthToken = peer.AuthToken != ""
	return peer
}

func (r *PinAgentStore) ListA2APeers(ctx context.Context, ownerID string) ([]pinagent.A2APeer, error) {
	var records []a2aPeerRow
	err := r.read.WithContext(ctx).Where("owner_id = ?", ownerID).
		Order("created_at DESC, id DESC").Find(&records).Error
	if err != nil {
		return nil, err
	}
	peers := make([]pinagent.A2APeer, len(records))
	for i, record := range records {
		peers[i] = record.peer()
	}
	return peers, nil
}

func (r *PinAgentStore) GetA2APeer(ctx context.Context, ownerID, id string) (pinagent.A2APeer, error) {
	record, err := readPinRecord[a2aPeerRow](pinScope(r.read.WithContext(ctx), ownerID, id))
	return record.peer(), err
}

func (r *PinAgentStore) CreateA2APeer(ctx context.Context, peer pinagent.A2APeer) (pinagent.A2APeer, error) {
	if peer.ID == "" || peer.OwnerID == "" {
		return pinagent.A2APeer{}, pinagent.ErrInvalid
	}
	now := time.Now().UTC()
	record := a2aPeerRow(peer)
	record.CreatedAt, record.UpdatedAt = now, now
	if err := r.db.WithContext(ctx).Create(&record).Error; err != nil {
		return pinagent.A2APeer{}, pinWriteError(r.db, err)
	}
	return record.peer(), nil
}

func (r *PinAgentStore) UpdateA2APeer(ctx context.Context, peer pinagent.A2APeer) (pinagent.A2APeer, error) {
	record, err := updatePinRecord[a2aPeerRow](ctx, r.pools, peer.OwnerID, peer.ID, map[string]any{
		"name": peer.Name, "description": peer.Description, "card_url": peer.CardURL, "endpoint": peer.Endpoint,
		"auth_token": peer.AuthToken, "enabled": peer.Enabled, "last_error": peer.LastError,
	})
	return record.peer(), err
}

func (r *PinAgentStore) DeleteA2APeer(ctx context.Context, ownerID, id string) error {
	return pinDeleteResult(pinScope(r.db.WithContext(ctx), ownerID, id).Delete(&a2aPeerRow{}))
}

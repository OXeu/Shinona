package sqlstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/OXeu/shinona/internal/pinagent"
)

var _ pinagent.WebPushStore = (*PinAgentStore)(nil)

type webPushSubscriptionRow struct {
	ID           string `gorm:"primaryKey"`
	OwnerID      string
	Endpoint     string
	EndpointHash string
	P256DH       string `gorm:"column:p256dh"`
	Auth         string
	UserAgent    string
	LastUsedAt   *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (webPushSubscriptionRow) TableName() string { return "web_push_subscriptions" }

func (record webPushSubscriptionRow) subscription() pinagent.WebPushSubscription {
	return pinagent.WebPushSubscription{
		ID: record.ID, OwnerID: record.OwnerID, Endpoint: record.Endpoint,
		P256DH: record.P256DH, Auth: record.Auth, UserAgent: record.UserAgent,
		LastUsedAt: record.LastUsedAt, CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt,
	}
}

func webPushEndpointHash(endpoint string) string {
	hash := sha256.Sum256([]byte(endpoint))
	return hex.EncodeToString(hash[:])
}

func (r *PinAgentStore) ListWebPushSubscriptions(ctx context.Context, ownerID string) ([]pinagent.WebPushSubscription, error) {
	var records []webPushSubscriptionRow
	err := r.read.WithContext(ctx).Where("owner_id = ?", ownerID).Order("created_at DESC, id DESC").Find(&records).Error
	if err != nil {
		return nil, err
	}
	subscriptions := make([]pinagent.WebPushSubscription, len(records))
	for i, record := range records {
		subscriptions[i] = record.subscription()
	}
	return subscriptions, nil
}

func (r *PinAgentStore) UpsertWebPushSubscription(ctx context.Context, sub pinagent.WebPushSubscription,
) (pinagent.WebPushSubscription, error) {
	if sub.ID == "" || sub.OwnerID == "" || sub.Endpoint == "" {
		return pinagent.WebPushSubscription{}, pinagent.ErrInvalid
	}
	var saved webPushSubscriptionRow
	err := r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		now := r.automationTime(time.Now())
		record := webPushSubscriptionRow{
			ID: sub.ID, OwnerID: sub.OwnerID, Endpoint: sub.Endpoint, EndpointHash: webPushEndpointHash(sub.Endpoint),
			P256DH: sub.P256DH, Auth: sub.Auth, UserAgent: sub.UserAgent,
			LastUsedAt: r.automationTimePtr(sub.LastUsedAt), CreatedAt: now, UpdatedAt: now,
		}
		// MySQL's duplicate-key clause also matches the primary key. Refresh only the requested owner's endpoint.
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&record).Error; err != nil {
			return err
		}
		query := func() *gorm.DB {
			return tx.Where("owner_id = ? AND endpoint_hash = ?", record.OwnerID, record.EndpointHash)
		}
		err := query().Model(&webPushSubscriptionRow{}).UpdateColumns(map[string]any{
			"p256dh": record.P256DH, "auth": record.Auth, "user_agent": record.UserAgent, "updated_at": now,
		}).Error
		if err != nil {
			return err
		}
		saved, err = readPinRecord[webPushSubscriptionRow](query())
		if errors.Is(err, pinagent.ErrNotFound) {
			return pinagent.ErrConflict
		}
		return err
	})
	if err != nil {
		return pinagent.WebPushSubscription{}, pinWriteError(r.db, err)
	}
	return saved.subscription(), nil
}

func (r *PinAgentStore) DeleteWebPushSubscription(ctx context.Context, ownerID, endpoint string) error {
	query := r.db.WithContext(ctx).Where("owner_id = ? AND endpoint_hash = ?", ownerID, webPushEndpointHash(endpoint))
	return pinDeleteResult(query.Delete(&webPushSubscriptionRow{}))
}

func (r *PinAgentStore) DeleteWebPushSubscriptionByID(ctx context.Context, ownerID, id string) error {
	return pinDeleteResult(pinScope(r.db.WithContext(ctx), ownerID, id).Delete(&webPushSubscriptionRow{}))
}

func (r *PinAgentStore) TouchWebPushSubscription(ctx context.Context, ownerID, id string, usedAt time.Time) error {
	query := func() *gorm.DB { return pinScope(r.db.WithContext(ctx), ownerID, id) }
	result := query().Model(&webPushSubscriptionRow{}).UpdateColumns(map[string]any{
		"last_used_at": r.automationTime(usedAt), "updated_at": r.automationTime(time.Now()),
	})
	if result.Error != nil || result.RowsAffected != 0 {
		return result.Error
	}
	return pinRecordError(query().Select("id").Take(&webPushSubscriptionRow{}).Error)
}

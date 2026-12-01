package sqlstore

import (
	"context"
	"math"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/pinagent"
)

type pinWebhookRow pinagent.Webhook

func (pinWebhookRow) TableName() string { return "pin_agent_webhooks" }

func (r *PinAgentStore) ListWebhooks(ctx context.Context, ownerID, pinAgentID string) ([]pinagent.Webhook, error) {
	var records []pinWebhookRow
	err := r.read.WithContext(ctx).Where("owner_id = ? AND pin_agent_id = ?", ownerID, pinAgentID).
		Order("created_at DESC, id DESC").Find(&records).Error
	if err != nil {
		return nil, err
	}
	hooks := make([]pinagent.Webhook, len(records))
	for i, record := range records {
		hooks[i] = pinagent.Webhook(record)
	}
	return hooks, nil
}

func (r *PinAgentStore) GetWebhook(ctx context.Context, ownerID, id string) (pinagent.Webhook, error) {
	record, err := readPinRecord[pinWebhookRow](pinScope(r.read.WithContext(ctx), ownerID, id))
	return pinagent.Webhook(record), err
}

func (r *PinAgentStore) GetWebhookByTokenHash(ctx context.Context, tokenHash string) (pinagent.Webhook, error) {
	record, err := readPinRecord[pinWebhookRow](r.read.WithContext(ctx).Where("token_hash = ?", tokenHash))
	return pinagent.Webhook(record), err
}

func (r *PinAgentStore) CreateWebhook(ctx context.Context, webhook pinagent.Webhook) (pinagent.Webhook, error) {
	if webhook.ID == "" || webhook.OwnerID == "" || webhook.PinAgentID == "" || webhook.TokenHash == "" {
		return pinagent.Webhook{}, pinagent.ErrInvalid
	}
	now := time.Now().UTC()
	record := pinWebhookRow(webhook)
	record.CreatedAt, record.UpdatedAt = now, now
	record.ExpiresAt = webhookUTC(record.ExpiresAt)
	record.LastTriggeredAt = webhookUTC(record.LastTriggeredAt)
	if err := r.db.WithContext(ctx).Create(&record).Error; err != nil {
		return pinagent.Webhook{}, pinWriteError(r.db, err)
	}
	return pinagent.Webhook(record), nil
}

func (r *PinAgentStore) UpdateWebhook(ctx context.Context, webhook pinagent.Webhook) (pinagent.Webhook, error) {
	record, err := updatePinRecord[pinWebhookRow](ctx, r.pools, webhook.OwnerID, webhook.ID, map[string]any{
		"name":            webhook.Name,
		"timeout_seconds": webhook.TimeoutSeconds,
		"expires_at":      webhookUTC(webhook.ExpiresAt),
		"max_calls":       webhook.MaxCalls,
	})
	return pinagent.Webhook(record), err
}

func webhookUTC(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	return new(value.UTC())
}

func (r *PinAgentStore) RotateWebhook(ctx context.Context, ownerID, id, tokenHash, secret string) (pinagent.Webhook, error) {
	if tokenHash == "" {
		return pinagent.Webhook{}, pinagent.ErrInvalid
	}
	updates := map[string]any{"token_hash": tokenHash}
	if secret != "" {
		updates["secret"] = secret
	}
	record, err := updatePinRecord[pinWebhookRow](ctx, r.pools, ownerID, id, updates)
	return pinagent.Webhook(record), err
}

func (r *PinAgentStore) DeleteWebhook(ctx context.Context, ownerID, id string) error {
	return pinDeleteResult(pinScope(r.db.WithContext(ctx), ownerID, id).Delete(&pinWebhookRow{}))
}

func (r *PinAgentStore) ConsumeWebhookCall(ctx context.Context, tokenHash string, now time.Time) (pinagent.WebhookConsumeResult, error) {
	now = now.UTC()
	var result pinagent.WebhookConsumeResult
	err := r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		record, err := readPinRecord[pinWebhookRow](lockRows(tx.Where("token_hash = ?", tokenHash)))
		if err != nil {
			return err
		}
		result = pinagent.WebhookConsumeResult{Webhook: pinagent.Webhook(record)}
		switch {
		case record.ExpiresAt != nil && !now.Before(*record.ExpiresAt):
			result.DestroyReason = "expired"
		default:
			if record.CallCount < math.MaxInt64 {
				result.Webhook.CallCount++
			}
			result.Webhook.LastTriggeredAt = &now
			result.Webhook.UpdatedAt = now
			if record.MaxCalls > 0 && result.Webhook.CallCount >= record.MaxCalls {
				result.DestroyReason = "call_limit_reached"
			}
		}
		result.Destroyed = result.DestroyReason != ""
		query := pinScope(tx.Model(&pinWebhookRow{}), record.OwnerID, record.ID)
		if result.Destroyed {
			return query.Delete(&pinWebhookRow{}).Error
		}
		return query.UpdateColumns(map[string]any{
			"call_count": result.Webhook.CallCount, "last_triggered_at": now, "updated_at": now,
		}).Error
	})
	if err != nil {
		return pinagent.WebhookConsumeResult{}, err
	}
	if result.DestroyReason == "expired" {
		// Expiration is reported after committing the removal.
		return result, pinagent.ErrExpired
	}
	return result, nil
}

func (r *PinAgentStore) SweepExpiredWebhooks(ctx context.Context, now time.Time, limit int) ([]pinagent.Webhook, error) {
	if limit <= 0 {
		return nil, nil
	}
	var records []pinWebhookRow
	err := r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		records = nil
		err := lockRows(tx.Where("expires_at IS NOT NULL AND expires_at <= ?", now.UTC())).
			Order("expires_at, id").Limit(limit).Find(&records).Error
		if err != nil || len(records) == 0 {
			return err
		}
		ids := make([]string, len(records))
		for i, record := range records {
			ids[i] = record.ID
		}
		return tx.Delete(&pinWebhookRow{}, "id IN ?", ids).Error
	})
	if err != nil {
		return nil, err
	}
	expired := make([]pinagent.Webhook, len(records))
	for i, record := range records {
		expired[i] = pinagent.Webhook(record)
	}
	return expired, nil
}

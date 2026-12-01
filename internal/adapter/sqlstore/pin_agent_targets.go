package sqlstore

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/OXeu/shinona/internal/pinagent"
)

var _ pinagent.TargetStore = (*PinAgentStore)(nil)

type a2aTargetRow struct {
	OwnerID       string `gorm:"primaryKey"`
	SourceAgentID string `gorm:"primaryKey"`
	TargetAgentID string `gorm:"primaryKey"`
	CreatedAt     time.Time
}

func (a2aTargetRow) TableName() string { return "pin_agent_a2a_targets" }

func (r *PinAgentStore) ListA2ATargetAgentIDs(ctx context.Context, ownerID, sourceAgentID string) ([]string, error) {
	var ids []string
	err := r.read.WithContext(ctx).Model(&a2aTargetRow{}).
		Where("owner_id = ? AND source_agent_id = ?", ownerID, sourceAgentID).
		Order("target_agent_id").Pluck("target_agent_id", &ids).Error
	return ids, err
}

func (r *PinAgentStore) SetA2ATargetAgent(ctx context.Context, ownerID, sourceAgentID, targetAgentID string, enabled bool) error {
	if sourceAgentID == targetAgentID {
		return pinagent.ErrInvalid
	}
	err := r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		var ids []string
		agents := tx.Model(&pinAgentRow{}).Where("owner_id = ? AND id IN ?", ownerID, []string{sourceAgentID, targetAgentID})
		if err := lockRows(agents.Order("id")).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) != 2 {
			return pinagent.ErrNotFound
		}
		if !enabled {
			return tx.Delete(&a2aTargetRow{}, "owner_id = ? AND source_agent_id = ? AND target_agent_id = ?",
				ownerID, sourceAgentID, targetAgentID).Error
		}
		record := a2aTargetRow{
			OwnerID: ownerID, SourceAgentID: sourceAgentID, TargetAgentID: targetAgentID, CreatedAt: time.Now().UTC(),
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&record).Error
	})
	return pinWriteError(r.db, err)
}

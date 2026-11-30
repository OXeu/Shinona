package sqlstore

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
)

func (r *ConversationStore) RequestStop(ctx context.Context, ownerID, sessionID, turnID string, now time.Time) error {
	return r.transaction(ctx, func(tx *gorm.DB) error {
		var item row
		err := lockRows(conversationTurns(tx, ownerID, sessionID)).
			Select(stopTargetColumns).Take(&item, "id = ? AND status IN ?", turnID, activeRunStatuses).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return run.ErrNotRunning
		}
		if err != nil {
			return err
		}
		return requestStop(tx, item, now)
	})
}

const stopTargetColumns = "id, owner_id, session_id, status, lease_owner, stop_requested_at"

var activeRunStatuses = []run.Status{run.Queued, run.Running}

func requestStop(tx *gorm.DB, item row, now time.Time) error {
	query := tx.Model(&row{}).Where("id = ? AND status = ?", item.ID, item.Status)
	if item.Status == run.Running && item.LeaseOwner != "" {
		if item.StopRequestedAt != nil {
			return nil
		}
		return query.UpdateColumns(map[string]any{"stop_requested_at": now, "live_revision": nextLiveRevision()}).Error
	}
	return finishStep(tx, query, item, terminalStepColumns(run.Stopped, now), nil)
}

func (r *ConversationStore) StopRequested(ctx context.Context, runID string) (bool, error) {
	var stopped bool
	err := r.read.WithContext(ctx).Raw(`SELECT EXISTS (SELECT 1 FROM runs
		WHERE id = ? AND status = ? AND stop_requested_at IS NOT NULL)`, runID, run.Running).Row().Scan(&stopped)
	return stopped, err
}

func (r *ConversationStore) RunningTurnState(ctx context.Context, ownerID, sessionID string) (string, string, error) {
	var record row
	err := conversationTurns(r.read.WithContext(ctx), ownerID, sessionID).Select("id", "live_revision").
		Where("status = ?", run.Running).Order("sequence, id").Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	return record.ID, run.Run(record).DatabaseRevision(), nil
}

func (r *ConversationStore) StopAccountRuns(ctx context.Context, ownerID string, now time.Time) error {
	return r.transaction(ctx, func(tx *gorm.DB) error {
		var active []row
		err := lockRows(tx.Model(&row{})).Select(stopTargetColumns).
			Where("owner_id = ? AND status IN ? AND reverted_at IS NULL", ownerID, activeRunStatuses).
			Order("id").Find(&active).Error
		if err != nil {
			return err
		}
		for _, item := range active {
			if err := requestStop(tx, item, now); err != nil {
				return err
			}
		}
		return nil
	})
}

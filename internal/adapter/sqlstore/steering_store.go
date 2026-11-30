package sqlstore

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
)

var _ run.SteeringRepository = (*ConversationStore)(nil)

type steeringRow struct {
	run.SteeringMessage `gorm:"embedded"`
	RunID               string
	OwnerID             string
	SessionID           string
	Sequence            int
	CreatedAt           time.Time
}

func (steeringRow) TableName() string { return "run_steering_messages" }

func steeringMessages(db *gorm.DB, runID string) *gorm.DB {
	return db.Model(&steeringRow{}).Where("run_id = ?", runID)
}

func pendingSteering(db *gorm.DB, runID string) *gorm.DB {
	return steeringMessages(db, runID).Where("delivered = ?", false)
}

func lockSteeringRun(db *gorm.DB) error {
	var item row
	err := lockRows(db.Select("id").Where("stop_requested_at IS NULL")).Take(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return run.ErrNotRunning
	}
	return err
}

func scopedSteeringRun(db *gorm.DB, ownerID, sessionID, runID string) *gorm.DB {
	return conversationTurns(db, ownerID, sessionID).Where("id = ? AND status = ?", runID, run.Running)
}

func bumpSteeringRevision(tx *gorm.DB, id string) error {
	return requireRunningUpdate(runningStep(tx, id, "").UpdateColumn("live_revision", nextLiveRevision()))
}

func (r *ConversationStore) EnqueueSteering(ctx context.Context, ownerID, sessionID, runID string,
	message run.SteeringMessage, now time.Time,
) error {
	return r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		if err := lockSteeringRun(scopedSteeringRun(tx, ownerID, sessionID, runID)); err != nil {
			return err
		}
		if err := checkSteeringAdmission(tx, runID); err != nil {
			return err
		}
		return insertSteering(tx, ownerID, sessionID, runID, message, now)
	})
}

func checkSteeringAdmission(tx *gorm.DB, runID string) error {
	var pending int64
	if err := pendingSteering(tx, runID).Count(&pending).Error; err != nil {
		return err
	}
	return run.CheckSteeringAdmission(pending)
}

func insertSteering(tx *gorm.DB, ownerID, sessionID, runID string, message run.SteeringMessage, now time.Time) error {
	var sequence int
	if err := steeringMessages(tx, runID).Select("COALESCE(MAX(sequence), 0)").Row().Scan(&sequence); err != nil {
		return err
	}
	message.Delivered = false
	if err := tx.Create(&steeringRow{
		SteeringMessage: message, RunID: runID, OwnerID: ownerID, SessionID: sessionID, Sequence: sequence + 1, CreatedAt: now,
	}).Error; err != nil {
		return err
	}
	return bumpSteeringRevision(tx, runID)
}

func (r *ConversationStore) TakeSteering(ctx context.Context, ownerID, sessionID, runID, messageID string) (run.PendingDraft, error) {
	var draft run.PendingDraft
	err := r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		if err := lockSteeringRun(scopedSteeringRun(tx, ownerID, sessionID, runID)); err != nil {
			return err
		}
		message, err := removeSteering(tx, runID, messageID)
		if err == nil {
			draft.Prompt = message.Text
		}
		return err
	})
	if err != nil {
		return run.PendingDraft{}, err
	}
	return draft, nil
}

func removeSteering(tx *gorm.DB, runID, messageID string) (steeringRow, error) {
	var message steeringRow
	query := func() *gorm.DB { return pendingSteering(tx, runID).Where("id = ?", messageID) }
	if err := query().Take(&message).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return message, run.ErrNotRunning
		}
		return message, err
	}
	if err := query().Delete(&steeringRow{}).Error; err != nil {
		return message, err
	}
	return message, bumpSteeringRevision(tx, runID)
}

func (r *ConversationStore) QueueSteering(ctx context.Context, item run.Run, messageID string) error {
	if len(item.Payload.Images) != 0 {
		return run.ErrImages
	}
	return r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		session, err := lockTurnSession(tx, item.OwnerID, item.SessionID)
		if err != nil {
			return err
		}
		var message steeringRow
		err = tx.Select("run_id").Take(&message, "id = ? AND owner_id = ? AND session_id = ? AND delivered = ?",
			messageID, item.OwnerID, item.SessionID, false).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return run.ErrNotRunning
		}
		if err != nil {
			return err
		}
		return queueSteeringMessage(tx, session, item, message.RunID, messageID)
	})
}

func queueSteeringMessage(tx *gorm.DB, session sessionRow, item run.Run, runID, messageID string) error {
	if err := lockSteeringRun(scopedSteeringRun(tx, item.OwnerID, item.SessionID, runID)); err != nil {
		return err
	}
	if err := checkTurnAdmission(tx, session, item, true); err != nil {
		return err
	}
	message, err := removeSteering(tx, runID, messageID)
	if err != nil {
		return err
	}
	item.Prompt, item.Status = message.Text, run.Queued
	item.Sequence = session.TurnCount + 1
	if err := insertQueuedTurn(tx, item); err != nil {
		return err
	}
	return tx.Model(&session).UpdateColumns(queuedSessionUpdates(session, item, "")).Error
}

func (r *ConversationStore) SteerQueued(ctx context.Context, ownerID, sessionID, queuedTurnID, targetRunID string, now time.Time) error {
	return r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		session, err := lockTurnSession(tx, ownerID, sessionID)
		if err != nil {
			return err
		}
		if err := lockSteeringRun(scopedSteeringRun(tx, ownerID, sessionID, targetRunID)); err != nil {
			return err
		}
		if err := checkSteeringAdmission(tx, targetRunID); err != nil {
			return err
		}
		item, err := findQueuedTurn(tx, ownerID, sessionID, queuedTurnID)
		if err != nil {
			return err
		}
		if len(item.Payload.Images) > 0 {
			return run.ErrImages
		}
		if err := removeQueuedTurn(tx, session, item, now); err != nil {
			return err
		}
		return insertSteering(tx, ownerID, sessionID, targetRunID, run.SteeringMessage{ID: item.ID, Text: item.Prompt}, now)
	})
}

func (r *ConversationStore) DrainSteering(ctx context.Context, runID string) ([]string, error) {
	return r.DrainLeasedSteering(ctx, runID, "")
}

// DrainLeasedSteering fences a worker whose lease was taken over.
func (r *ConversationStore) DrainLeasedSteering(ctx context.Context, runID, leaseOwner string) ([]string, error) {
	var texts []string
	err := r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		texts = nil
		if err := lockSteeringRun(runningStep(tx, runID, leaseOwner)); err != nil {
			return err
		}
		err := pendingSteering(tx, runID).Order("sequence").Pluck("text", &texts).Error
		if err != nil || len(texts) == 0 {
			return err
		}
		if err := pendingSteering(tx, runID).UpdateColumn("delivered", true).Error; err != nil {
			return err
		}
		return bumpSteeringRevision(tx, runID)
	})
	if err != nil {
		return nil, err
	}
	return texts, nil
}

// CheckpointSteering records delivery only if the messages are in a durable checkpoint.
func (r *ConversationStore) CheckpointSteering(ctx context.Context, runID, leaseOwner string,
	build func([]string) (run.StepCheckpoint, error),
) error {
	return r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		if err := lockSteeringRun(ownedStep(tx, runID, leaseOwner)); err != nil {
			return err
		}
		var texts []string
		if err := pendingSteering(tx, runID).Order("sequence").Pluck("text", &texts).Error; err != nil {
			return err
		}
		checkpoint, err := build(texts)
		if err != nil || len(texts) == 0 {
			return err
		}
		if err := saveStepCheckpoint(tx, runID, leaseOwner, checkpoint); err != nil {
			return err
		}
		return pendingSteering(tx, runID).UpdateColumn("delivered", true).Error
	})
}

func (r *ConversationStore) ListSteering(ctx context.Context, runID string) ([]run.SteeringMessage, error) {
	return listSteering(r.read.WithContext(ctx), runID)
}

func listSteering(db *gorm.DB, runID string) ([]run.SteeringMessage, error) {
	var messages []run.SteeringMessage
	err := steeringMessages(db, runID).Select("id", "text", "delivered").Order("sequence").Find(&messages).Error
	return messages, err
}

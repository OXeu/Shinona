package sqlstore

import (
	"context"
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/timing"
)

func (r *ConversationStore) Enqueue(ctx context.Context, item run.Run, firstTitle string, queue bool) (run.Run, error) {
	return r.enqueue(ctx, item, firstTitle, queue, nil)
}

func (r *ConversationStore) EnqueueRetry(ctx context.Context, item run.Run, options run.RetryOptions) (run.Run, error) {
	return r.enqueue(ctx, item, "", false, &options)
}

func (r *ConversationStore) enqueue(ctx context.Context, item run.Run, firstTitle string,
	queue bool, retry *run.RetryOptions,
) (run.Run, error) {
	defer timing.Start(ctx, engineOf(r.db)+"_enqueue")()
	var attachments, copied []runAttachmentRow
	if retry == nil {
		var err error
		attachments, err = decodeRunAttachments(item.ID, item.Payload.Images)
		if err != nil {
			return item, err
		}
	} else {
		db := r.read.WithContext(ctx)
		source := conversationTurns(db, item.OwnerID, item.SessionID).Select("id").Where("id = ?", item.RetryOf)
		if err := db.Select("position", "content").Where("turn_id IN (?)", source).Find(&copied).Error; err != nil {
			return item, err
		}
	}
	err := r.transaction(ctx, func(tx *gorm.DB) error {
		session, err := lockTurnSession(tx, item.OwnerID, item.SessionID)
		if err != nil {
			return err
		}
		if err := checkTurnAdmission(tx, session, item, queue); err != nil {
			return err
		}
		if retry != nil {
			if err := prepareRetry(tx, session, &item, *retry); err != nil {
				return err
			}
		}

		return appendQueuedTurn(tx, session, &item, firstTitle, func() error {
			if retry == nil {
				return insertRunAttachments(tx, attachments)
			}
			return copyRunAttachments(tx, item.RetryOf, item.ID, item.Payload.Images, copied)
		})
	})
	if err == nil && len(item.Payload.Images) != 0 {
		encodeRunAttachments(item.Payload.Images, copied)
	}
	return item, err
}

func prepareRetry(tx *gorm.DB, session sessionRow, item *run.Run, retry run.RetryOptions) error {
	var previous transcriptRow
	err := conversationTurns(tx, item.OwnerID, item.SessionID).Select("id", "sequence", "status", "prompt", "payload").
		Take(&previous, "id = ?", item.RetryOf).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return run.ErrRetryTurn
	}
	if err != nil {
		return err
	}
	if err := describeSession(session).CheckRetry(previous.Run.Sequence, previous.Run.Status); err != nil {
		return err
	}
	original, err := previous.turn()
	if err != nil {
		return err
	}
	item.Prompt, item.Payload = original.Prompt, original.Payload
	item.Payload.Options = retry.Apply(item.Payload.Options)
	return nil
}

func (r *ConversationStore) StopQueued(ctx context.Context, owner, sessionID, id string, now time.Time) error {
	return r.transaction(ctx, func(tx *gorm.DB) error {
		turn := func() *gorm.DB { return conversationTurns(tx, owner, sessionID).Where("id = ?", id) }
		result := turn().Where("status = ?", run.Queued).
			Updates(map[string]any{"status": run.Stopped, "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			var record row
			err := turn().Select("status").Take(&record).Error
			switch {
			case errors.Is(err, gorm.ErrRecordNotFound):
				return run.ErrNotRunning
			case err != nil:
				return err
			case record.Status == run.Running:
				return run.ErrTurnClaimed
			default:
				return run.ErrNotRunning
			}
		}
		return sessionScope(tx, owner).Where("id = ?", sessionID).UpdateColumn("updated_at", now).Error
	})
}

func (r *ConversationStore) TakeQueued(ctx context.Context, owner, sessionID, id string,
	textOnly bool, now time.Time,
) (run.PendingDraft, error) {
	var draft run.PendingDraft
	var attachments []runAttachmentRow
	err := r.transaction(ctx, func(tx *gorm.DB) error {
		session, err := lockTurnSession(tx, owner, sessionID)
		if err != nil {
			return err
		}
		item, err := findQueuedTurn(tx, owner, sessionID, id)
		if err != nil {
			return err
		}
		if textOnly && len(item.Payload.Images) > 0 {
			return run.ErrImages
		}
		attachments, err = readRunAttachments(tx, item.ID, item.Payload.Images)
		if err != nil {
			return err
		}
		draft = run.PendingDraft{Prompt: item.Prompt, Images: item.Payload.Images}
		return removeQueuedTurn(tx, session, item, now)
	})
	if err == nil {
		encodeRunAttachments(draft.Images, attachments)
	}
	return draft, err
}

func lastTurnSequence(db *gorm.DB, owner, sessionID string) (int, error) {
	var last row
	err := conversationTurns(db, owner, sessionID).Select("sequence").Order("sequence DESC").Take(&last).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = nil
	}
	return last.Sequence, err
}

func lockTurnSession(tx *gorm.DB, ownerID, sessionID string) (sessionRow, error) {
	var session sessionRow
	err := lockRows(sessionScope(tx, ownerID)).Take(&session, "id = ?", sessionID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return session, run.ErrSession
	}
	return session, err
}

func checkTurnAdmission(tx *gorm.DB, session sessionRow, item run.Run, queue bool) error {
	if session.ProjectID != item.ProjectID {
		return run.ErrWorkspaceBusy
	}
	var active int64
	err := conversationTurns(tx, item.OwnerID, session.ID).Where("status IN ?", activeRunStatuses).Count(&active).Error
	if err != nil {
		return err
	}
	return run.CheckTurnAdmission(active, queue)
}

func appendQueuedTurn(tx *gorm.DB, session sessionRow, item *run.Run, firstTitle string, writeAttachments func() error) error {
	item.Sequence = session.TurnCount + 1
	record := row(*item)
	record.Payload.Images = slices.Clone(record.Payload.Images)
	for i := range record.Payload.Images {
		record.Payload.Images[i].Data = ""
	}
	if err := tx.Create(&record).Error; err != nil {
		return err
	}
	if writeAttachments != nil {
		if err := writeAttachments(); err != nil {
			return err
		}
	}
	updates := map[string]any{"turn_count": item.Sequence, "updated_at": item.UpdatedAt}
	if title := describeSession(session).TitleAfterAppend(firstTitle); title != session.Title {
		updates["title"] = title
	}
	return tx.Model(&session).UpdateColumns(updates).Error
}

func queuedTurn(db *gorm.DB, ownerID, sessionID, id string) *gorm.DB {
	return conversationTurns(db, ownerID, sessionID).Where("id = ? AND status = ?", id, run.Queued)
}

func findQueuedTurn(tx *gorm.DB, ownerID, sessionID, id string) (row, error) {
	var item row
	err := lockRows(queuedTurn(tx, ownerID, sessionID, id)).Select("id", "sequence", "prompt", "payload").Take(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return item, run.ErrNotRunning
	}
	return item, err
}

func removeQueuedTurn(tx *gorm.DB, session sessionRow, item row, now time.Time) error {
	if err := requireRunningUpdate(queuedTurn(tx, session.OwnerID, session.ID, item.ID).Delete(&row{})); err != nil {
		return err
	}
	updates := map[string]any{"updated_at": now}
	if item.Sequence == session.TurnCount {
		sequence, err := lastTurnSequence(tx, session.OwnerID, session.ID)
		if err != nil {
			return err
		}
		updates["turn_count"] = sequence
		updates["read_through"] = min(session.ReadThrough, sequence)
		if title := describeSession(session).TitleAfterRemoval(sequence); title != session.Title {
			updates["title"] = title
		}
	}
	return sessionScope(tx, session.OwnerID).Where("id = ?", session.ID).UpdateColumns(updates).Error
}

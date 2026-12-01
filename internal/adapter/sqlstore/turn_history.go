package sqlstore

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
)

func (r *ConversationStore) History(ctx context.Context, turn run.Run, limit int) ([]run.Exchange, error) {
	var records []row
	db := r.read.WithContext(ctx)
	if err := historyQuery(db, turn, limit).Find(&records).Error; err != nil {
		return nil, err
	}
	// The first query fixes membership and order, including the checkpoint.
	// Historical attachment contents are immutable. A revert changes visibility
	// but leaves those bytes in storage, so each batch can read independently.
	attachments := db.Where(`EXISTS (SELECT 1 FROM runs AS source
		WHERE source.id = run_attachments.turn_id AND source.owner_id = ? AND source.session_id = ?)`, turn.OwnerID, turn.SessionID)
	if err := hydrateRunAttachments(attachments, records); err != nil {
		return nil, err
	}
	history := make([]run.Exchange, len(records))
	for i, record := range records {
		for index, image := range record.Payload.Images {
			if image.Data == "" {
				return nil, fmt.Errorf("missing image %d for history turn %s", index+1, record.ID)
			}
		}
		history[len(records)-1-i] = run.Exchange{
			Prompt: record.Prompt, Output: record.Output, Steering: record.Steering, Images: record.Payload.Images,
			AgentMessages: record.AgentMessages, CompactedContext: record.CompactedContext, System: record.Payload.System,
		}
	}
	return history, nil
}

func historyQuery(db *gorm.DB, turn run.Run, limit int) *gorm.DB {
	// Keep each attempt in the transcript and include only its latest retry in model history.
	retried := conversationTurns(db, turn.OwnerID, turn.SessionID).Select("retry_of").
		Where("sequence <= ? AND retry_of <> ''", turn.Sequence).
		Where("status <> ? OR started_at IS NOT NULL", run.Stopped)
	eligibleTurns := func() *gorm.DB {
		return conversationTurns(db, turn.OwnerID, turn.SessionID).
			Where("sequence < ?", turn.Sequence).
			Where("id NOT IN (?)", retried).
			Where("(status IN ? OR (status = ? AND started_at IS NOT NULL))", []run.Status{run.Succeeded, run.Failed}, run.Stopped)
	}
	query := eligibleTurns().Order("sequence DESC")
	if limit > 0 {
		return query.Select("id", "prompt", "output", "steering", "payload", "agent_messages", "compacted_context").Limit(limit)
	}
	const hasCheckpoint = "length(compacted_context) > 0"
	checkpoint := eligibleTurns().Select("sequence").Where(hasCheckpoint).Order("sequence DESC").Limit(1)
	// The checkpoint already contains context through its own turn. Omit that
	// turn's original payload so attachment hydration reads only later images.
	return query.Select(`id, prompt, output, steering, compacted_context,
		CASE WHEN `+hasCheckpoint+` THEN NULL ELSE payload END AS payload,
		CASE WHEN `+hasCheckpoint+` THEN NULL ELSE agent_messages END AS agent_messages`).
		Where("sequence >= COALESCE((?), 0)", checkpoint)
}

// AdoptLegacy explicitly assigns unowned runs from the pre-login schema.

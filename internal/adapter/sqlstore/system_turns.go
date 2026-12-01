package sqlstore

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
)

func (r *ConversationStore) FindTurn(ctx context.Context, ownerID, sessionID, id string) (run.Run, error) {
	var record row
	err := conversationTurns(r.read.WithContext(ctx), ownerID, sessionID).
		Select("runs.*, "+claimedTurnProject).Take(&record, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = run.ErrSession
	}
	return run.Run(record), err
}

func (r *ConversationStore) RunningTurnSystem(ctx context.Context, ownerID, sessionID string) (*run.SystemMessage, error) {
	var record row
	err := conversationTurns(r.read.WithContext(ctx), ownerID, sessionID).
		Select("payload").Where("status = ?", run.Running).Order("sequence").Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return record.Payload.System, err
}

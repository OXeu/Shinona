package sqlstore

import (
	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
)

func hydrateTranscriptSteering(tx *gorm.DB, turns []transcriptRow, earlier *transcriptRow) error {
	var running map[string]*transcriptRow
	var ids []string
	add := func(turn *transcriptRow) {
		if turn.Run.Status != run.Running {
			return
		}
		if running == nil {
			running = make(map[string]*transcriptRow)
		}
		running[turn.Run.ID] = turn
		ids = append(ids, turn.Run.ID)
	}
	for i := range turns {
		add(&turns[i])
	}
	if earlier != nil {
		add(earlier)
	}
	if len(ids) == 0 {
		return nil
	}
	var messages []steeringRow
	err := tx.Select("id", "run_id", "text", "delivered").Where("run_id IN ?", ids).Order("run_id, sequence").Find(&messages).Error
	if err != nil {
		return err
	}
	for _, message := range messages {
		turn := running[message.RunID]
		turn.LiveSteering = append(turn.LiveSteering, message.SteeringMessage)
	}
	return nil
}

package sqlstore

import (
	"context"
	"time"

	"github.com/OXeu/shinona/internal/pinagent"
)

type a2aTaskRow pinagent.A2ATask

func (a2aTaskRow) TableName() string { return "pin_agent_a2a_tasks" }

func (r *PinAgentStore) CreateA2ATask(ctx context.Context, task pinagent.A2ATask) (pinagent.A2ATask, error) {
	if task.ID == "" || task.OwnerID == "" || task.PinAgentID == "" {
		return pinagent.A2ATask{}, pinagent.ErrInvalid
	}
	now := time.Now().UTC()
	record := a2aTaskRow(task)
	record.CreatedAt, record.UpdatedAt = now, now
	if err := r.db.WithContext(ctx).Create(&record).Error; err != nil {
		return pinagent.A2ATask{}, pinWriteError(r.db, err)
	}
	return pinagent.A2ATask(record), nil
}

func (r *PinAgentStore) GetA2ATask(ctx context.Context, ownerID, id string) (pinagent.A2ATask, error) {
	record, err := readPinRecord[a2aTaskRow](pinScope(r.read.WithContext(ctx), ownerID, id))
	return pinagent.A2ATask(record), err
}

func (r *PinAgentStore) UpdateA2ATask(ctx context.Context, task pinagent.A2ATask) (pinagent.A2ATask, error) {
	record, err := updatePinRecord[a2aTaskRow](ctx, r.pools, task.OwnerID, task.ID, map[string]any{
		"remote_task_id": task.RemoteTaskID, "run_id": task.RunID, "state": task.State,
		"reply_text": task.ReplyText, "error_text": task.ErrorText,
	})
	return pinagent.A2ATask(record), err
}

func (r *PinAgentStore) ListA2ATasks(ctx context.Context, ownerID, pinAgentID string, limit int) ([]pinagent.A2ATask, error) {
	query := r.read.WithContext(ctx).Where("owner_id = ? AND pin_agent_id = ?", ownerID, pinAgentID).
		Order("created_at DESC, id DESC")
	if limit > 0 {
		query = query.Limit(limit)
	}
	var records []a2aTaskRow
	if err := query.Find(&records).Error; err != nil {
		return nil, err
	}
	tasks := make([]pinagent.A2ATask, len(records))
	for i, record := range records {
		tasks[i] = pinagent.A2ATask(record)
	}
	return tasks, nil
}

func (r *PinAgentStore) ListPendingA2ATasks(ctx context.Context) ([]pinagent.A2ATask, error) {
	var tasks []pinagent.A2ATask
	err := r.read.WithContext(ctx).Model(&a2aTaskRow{}).Select("pin_agent_a2a_tasks.*").
		Joins("JOIN users ON users.id = pin_agent_a2a_tasks.owner_id").
		Where("pin_agent_a2a_tasks.state IN ? AND users.disabled = ?", []string{"submitted", "working"}, false).
		Order("pin_agent_a2a_tasks.created_at ASC, pin_agent_a2a_tasks.id ASC").Find(&tasks).Error
	return tasks, err
}

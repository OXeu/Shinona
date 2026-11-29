package sqlstore

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/timing"
)

type row struct {
	ID               string `gorm:"primaryKey"`
	OwnerID          string
	SessionID        string `gorm:"index:idx_turns_session,priority:1;index:idx_runs_session_status_sequence,priority:1;index:idx_runs_retries,priority:1"`
	ProjectID        string `gorm:"->;-:migration"`
	RetryOf          string
	Sequence         int `gorm:"index:idx_turns_session,priority:2;index:idx_runs_session_status_sequence,priority:3;index:idx_runs_retries,priority:2"`
	Policy           sandbox.Policy
	Backend          string
	Prompt           string                `gorm:"not null"`
	Payload          run.Payload           `gorm:"serializer:json"`
	Steering         []run.SteeringMessage `gorm:"serializer:json"`
	Parts            []run.TurnPart        `gorm:"serializer:json"`
	AgentMessages    []byte
	CompactedContext []byte
	ContextTokens    int
	ContextWindow    int
	TokenUsage       *run.TokenUsage  `gorm:"serializer:json"`
	LiveContext      run.ContextUsage `gorm:"-"`
	Status           run.Status       `gorm:"not null;index:idx_runs_queue,priority:1;index:idx_runs_session_status_sequence,priority:2"`
	Output           string
	CreatedAt        time.Time `gorm:"not null;index:idx_runs_queue,priority:2"`
	StartedAt        *time.Time
	UpdatedAt        time.Time `gorm:"not null"`
	RevertedAt       *time.Time
}

func (row) TableName() string { return "runs" }

func (r *ConversationStore) ClaimNext(ctx context.Context, now time.Time) (*run.Run, error) {
	if r.read != r.db {
		// An idle queue or a queue with only blocked sessions can skip the writer.
		// Only the atomic update selects a turn and checks its session order.
		var available bool
		probe := timing.Start(ctx, engineOf(r.db))
		err := r.read.Statement.ConnPool.QueryRowContext(ctx, queuedProjectProbe).Scan(&available)
		probe()
		if err != nil || !available {
			return nil, err
		}
	}

	db := r.db.WithContext(ctx)
	for range claimAttempts {
		claimed, err := claimNext(db, now)
		if err != nil || claimed != nil {
			return claimed, err
		}
	}
	return nil, nil
}

// claimAttempts bounds the cost when another worker wins the same candidate.
const claimAttempts = 5

const claimedTurnProject = `(SELECT project_id FROM agent_sessions
	WHERE owner_id = runs.owner_id AND id = runs.session_id) AS project_id`

func claimNext(db *gorm.DB, now time.Time) (*run.Run, error) {
	var candidates []string
	if err := eligibleTurns(db).Order("candidate.created_at, candidate.id").Limit(1).
		Pluck("candidate.id", &candidates).Error; err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	claimed := db.Model(&row{}).Where("id = ? AND status = ?", candidates[0], run.Queued).
		Updates(map[string]any{"status": run.Running, "started_at": now, "updated_at": now})
	if claimed.Error != nil {
		return nil, claimed.Error
	}
	if claimed.RowsAffected == 0 {
		return nil, nil
	}
	var records []row
	if err := db.Model(&records).Select("runs.*, "+claimedTurnProject).
		Where("runs.id = ?", candidates[0]).Find(&records).Error; err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, nil
	}
	item := run.Run(records[0])
	return &item, nil
}

// A candidate waits only for an earlier turn of its own session. Turns of
// different sessions, in one project or in different projects, do not wait.
const queuedProjectProbe = `SELECT EXISTS (
	SELECT 1 FROM runs AS candidate
	WHERE candidate.status = 'QUEUED' AND candidate.owner_id <> '' AND candidate.session_id <> ''
	AND NOT EXISTS (
		SELECT 1 FROM runs AS earlier WHERE earlier.session_id = candidate.session_id
		AND earlier.sequence < candidate.sequence AND earlier.status IN ('QUEUED', 'RUNNING')
	)
)`

func eligibleTurns(db *gorm.DB) *gorm.DB {
	return db.Table("runs AS candidate").Select("candidate.id").
		Where("candidate.status = ? AND candidate.owner_id <> '' AND candidate.session_id <> ''", run.Queued).
		Where(`NOT EXISTS (
			SELECT 1 FROM runs AS earlier WHERE earlier.session_id = candidate.session_id
			AND earlier.sequence < candidate.sequence AND earlier.status IN ?
		)`, []run.Status{run.Queued, run.Running})
}

func (r *ConversationStore) Complete(ctx context.Context, id string, completion run.Completion) error {
	updates := map[string]any{
		"status": completion.Status, "output": completion.Output, "updated_at": completion.UpdatedAt,
		"context_tokens": completion.ContextTokens, "context_window": completion.ContextWindow,
		"agent_messages": completion.AgentMessages, "compacted_context": completion.CompactedContext,
	}
	for _, field := range []struct {
		column string
		value  any
		empty  bool
	}{
		{"steering", completion.Steering, len(completion.Steering) == 0},
		{"parts", completion.Parts, len(completion.Parts) == 0},
		{"token_usage", completion.TokenUsage, completion.TokenUsage == nil},
	} {
		if field.empty {
			updates[field.column] = nil
			continue
		}
		data, err := json.Marshal(field.value)
		if err != nil {
			return err
		}
		updates[field.column] = string(data)
	}
	if completion.Unstarted {
		updates["started_at"] = nil
	}
	return r.transaction(ctx, func(tx *gorm.DB) error {
		var running []string
		if err := tx.Model(&row{}).Where("id = ? AND status = ?", id, run.Running).
			Limit(1).Pluck("session_id", &running).Error; err != nil {
			return err
		}
		if len(running) == 0 {
			return fmt.Errorf("complete run %s: %w", id, run.ErrNotRunning)
		}
		result := tx.Model(&row{}).Where("id = ? AND status = ?", id, run.Running).Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return fmt.Errorf("complete run %s: %w", id, run.ErrNotRunning)
		}
		// A delayed completion may commit after another turn has been queued.
		// Preserve the newer session activity while recording the actual finish time.
		return tx.Model(&sessionRow{}).Where("id = ? AND updated_at < ?", running[0], completion.UpdatedAt).
			UpdateColumn("updated_at", completion.UpdatedAt).Error
	})
}

func (r *ConversationStore) FailInterrupted(ctx context.Context, now time.Time) error {
	return r.transaction(ctx, func(tx *gorm.DB) error {
		var interrupted []struct {
			ID        string
			OwnerID   string
			SessionID string
			Parts     *string
		}
		if err := tx.Model(&row{}).Select("id", "owner_id", "session_id", "parts").
			Where("status = ? AND reverted_at IS NULL", run.Running).Find(&interrupted).Error; err != nil {
			return err
		}
		updated := map[string]struct{ owner, session string }{}
		for _, item := range interrupted {
			if item.SessionID != "" {
				updated[item.SessionID] = struct{ owner, session string }{owner: item.OwnerID, session: item.SessionID}
			}
		}
		for _, activity := range updated {
			if err := tx.Model(&sessionRow{}).
				Where("owner_id = ? AND id = ? AND archived_at IS NULL AND updated_at < ?",
					activity.owner, activity.session, now).
				UpdateColumn("updated_at", now).Error; err != nil {
				return err
			}
		}
		for _, item := range interrupted {
			// Preserve existing parts. An unreadable value must not block startup.
			parts := []run.TurnPart{}
			if item.Parts != nil {
				if err := json.Unmarshal([]byte(*item.Parts), &parts); err != nil {
					parts = []run.TurnPart{}
				}
			}
			parts = append(parts, run.TurnPart{Kind: "failure", Text: run.FailureInterrupted})
			stored, err := json.Marshal(parts)
			if err != nil {
				return err
			}
			if err := tx.Model(&row{}).Where("id = ?", item.ID).
				Updates(map[string]any{"status": run.Failed, "updated_at": now, "parts": string(stored)}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

var _ run.WorkerRepository = (*ConversationStore)(nil)

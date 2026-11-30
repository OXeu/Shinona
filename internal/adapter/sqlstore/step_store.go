package sqlstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/OXeu/shinona/internal/run"
)

var _ run.StepStore = (*ConversationStore)(nil)

func nextLiveRevision() clause.Expr {
	return gorm.Expr("COALESCE(live_revision, 0) + 1")
}

func runningStep(db *gorm.DB, id, leaseOwner string) *gorm.DB {
	query := db.Model(&row{}).Where("id = ? AND status = ? AND reverted_at IS NULL", id, run.Running)
	if leaseOwner != "" {
		query = query.Where("lease_owner = ?", leaseOwner)
	}
	return query
}

func ownedStep(db *gorm.DB, id, leaseOwner string) *gorm.DB {
	query := runningStep(db, id, leaseOwner)
	if leaseOwner == "" {
		query = query.Where("lease_owner IS NULL OR lease_owner = ''")
	}
	return query
}

func (r *ConversationStore) RenewLease(ctx context.Context, runID, leaseOwner string, expiresAt time.Time) (bool, error) {
	result := ownedStep(r.db.WithContext(ctx), runID, leaseOwner).Where("lease_expires_at IS NOT NULL").
		UpdateColumn("lease_expires_at", expiresAt)
	return result.RowsAffected != 0, result.Error
}

func (r *ConversationStore) SaveLiveProgress(ctx context.Context, runID, leaseOwner string,
	parts []run.TurnPart, usage run.ContextUsage,
) error {
	updates := map[string]any{"live_revision": nextLiveRevision()}
	if err := setRunJSON(updates, "parts", parts, len(parts) == 0); err != nil {
		return err
	}
	if err := setRunJSON(updates, "live_context", usage, usage == (run.ContextUsage{})); err != nil {
		return err
	}
	return updateOwnedStep(r.db.WithContext(ctx), runID, leaseOwner, updates)
}

func (r *ConversationStore) SaveStepCheckpoint(ctx context.Context, runID, leaseOwner string, checkpoint run.StepCheckpoint) error {
	return saveStepCheckpoint(r.db.WithContext(ctx), runID, leaseOwner, checkpoint)
}

func saveStepCheckpoint(db *gorm.DB, runID, leaseOwner string, checkpoint run.StepCheckpoint) error {
	updates := map[string]any{"step_index": checkpoint.StepIndex, "live_revision": nextLiveRevision()}
	if err := setRunResult(updates, checkpoint.Result()); err != nil {
		return err
	}
	if err := setRunJSON(updates, "checkpoint_parts", checkpoint.Parts, false); err != nil {
		return err
	}
	return updateOwnedStep(db, runID, leaseOwner, updates)
}

func (r *ConversationStore) YieldStep(ctx context.Context, runID, leaseOwner string, nextStep int) error {
	return requireRunningUpdate(ownedStep(r.db.WithContext(ctx), runID, leaseOwner).
		Where("stop_requested_at IS NULL").UpdateColumns(map[string]any{
		"step_index": nextStep, "lease_owner": nil, "lease_expires_at": nil, "live_revision": nextLiveRevision(),
	}))
}

func updateOwnedStep(db *gorm.DB, id, leaseOwner string, updates map[string]any) error {
	return requireRunningUpdate(ownedStep(db, id, leaseOwner).UpdateColumns(updates))
}

func requireRunningUpdate(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return run.ErrNotRunning
	}
	return nil
}

func (r *ConversationStore) Complete(ctx context.Context, id string, completion run.Completion) error {
	return r.CompleteStep(ctx, id, "", completion)
}

func (r *ConversationStore) CompleteStep(ctx context.Context, id, leaseOwner string, completion run.Completion) error {
	return r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		query := func() *gorm.DB { return ownedStep(tx, id, leaseOwner) }
		var item row
		err := lockRows(query().Select("id", "owner_id", "session_id", "stop_requested_at")).Take(&item).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("complete run %s: %w", id, run.ErrNotRunning)
		}
		if err != nil {
			return err
		}
		status := completion.Status
		if item.StopRequestedAt != nil {
			status = run.Stopped
		} else if completion.AwaitSteering {
			if err := checkFinalSteering(tx, id); err != nil {
				return err
			}
		}
		updates := terminalStepColumns(status, completion.UpdatedAt)
		updates["output"] = completion.Output
		if completion.Unstarted {
			updates["started_at"] = nil
		}
		if err := setRunResult(updates, completion.Result); err != nil {
			return err
		}
		return finishStep(tx, query(), item, updates, completion.Steering)
	})
}

func checkFinalSteering(tx *gorm.DB, id string) error {
	var pending int64
	if err := pendingSteering(tx, id).Count(&pending).Error; err != nil {
		return err
	}
	if pending != 0 {
		return run.ErrPendingSteering
	}
	return nil
}

func terminalStepColumns(status run.Status, now time.Time) map[string]any {
	return map[string]any{
		"status": status, "updated_at": now, "lease_owner": nil, "lease_expires_at": nil, "stop_requested_at": nil,
		"live_context": nil, "checkpoint_parts": nil,
	}
}

func finishStep(tx, query *gorm.DB, item row, updates map[string]any, steering []run.SteeringMessage) error {
	if len(steering) == 0 {
		var err error
		steering, err = listSteering(tx, item.ID)
		if err != nil {
			return err
		}
	}
	if len(steering) != 0 {
		if err := setRunJSON(updates, "steering", steering, false); err != nil {
			return err
		}
	}
	if err := requireRunningUpdate(query.UpdateColumns(updates)); err != nil {
		return err
	}
	// A delayed completion may commit after another turn has been queued.
	// Preserve the newer session activity while recording the actual finish time.
	return sessionScope(tx, item.OwnerID).Where("id = ? AND updated_at < ?", item.SessionID, updates["updated_at"]).
		UpdateColumn("updated_at", updates["updated_at"]).Error
}

func setRunResult(updates map[string]any, result run.Result) error {
	updates["agent_messages"] = result.AgentMessages
	updates["compacted_context"] = result.CompactedContext
	updates["context_tokens"] = result.ContextTokens
	updates["context_window"] = result.ContextWindow
	if err := setRunJSON(updates, "parts", result.Parts, len(result.Parts) == 0); err != nil {
		return err
	}
	return setRunJSON(updates, "token_usage", result.TokenUsage, result.TokenUsage == nil)
}

func setRunJSON(updates map[string]any, column string, value any, empty bool) error {
	if empty {
		updates[column] = nil
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	updates[column] = string(data)
	return nil
}

func (r *ConversationStore) SweepExpiredLeases(ctx context.Context, now time.Time, limit int) ([]run.Run, error) {
	if limit <= 0 {
		return nil, nil
	}
	var resumable []run.Run
	err := r.transaction(ctx, func(tx *gorm.DB) error {
		resumable = nil
		var expired []row
		err := lockRows(tx.Model(&row{})).Select("id", "owner_id", "session_id", "stop_requested_at").
			Where("status = ? AND reverted_at IS NULL AND lease_expires_at <= ?", run.Running, now).
			Order("lease_expires_at, id").Limit(limit).Find(&expired).Error
		if err != nil {
			return err
		}
		for _, item := range expired {
			step, err := expireStep(tx, item, now)
			if err != nil {
				return err
			}
			if step != nil {
				resumable = append(resumable, *step)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return resumable, nil
}

func expireStep(tx *gorm.DB, item row, now time.Time) (*run.Run, error) {
	query := runningStep(tx, item.ID, "")
	if item.StopRequestedAt != nil {
		return nil, finishStep(tx, query, item, terminalStepColumns(run.Stopped, now), nil)
	}
	if err := query.UpdateColumns(map[string]any{
		"lease_owner": nil, "lease_expires_at": nil, "live_revision": nextLiveRevision(),
	}).Error; err != nil {
		return nil, err
	}
	step, err := readStep(tx, item.ID)
	return &step, err
}

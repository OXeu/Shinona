package sqlstore

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/timing"
)

func (r *ConversationStore) ClaimNext(ctx context.Context, now time.Time) (*run.Run, error) {
	return r.ClaimStep(ctx, "", "", now, 0)
}

// claimAttempts bounds the cost when another worker wins the same candidate.
const claimAttempts = 5

type stepCandidate struct {
	ID        string
	OwnerID   string
	ProjectID string
}

func claimableTurns(db *gorm.DB, now time.Time, allowResume bool) *gorm.DB {
	if allowResume {
		return db.Where(`(status = ? OR (status = ? AND stop_requested_at IS NULL
			AND (lease_owner IS NULL OR lease_expires_at IS NULL OR lease_expires_at <= ?)))`, run.Queued, run.Running, now)
	}
	return db.Where("status = ?", run.Queued)
}

// A candidate waits only for an earlier turn of its own session. Turns of
// different sessions, in one project or in different projects, do not wait.
func eligibleTurns(db *gorm.DB, now time.Time, allowResume bool) *gorm.DB {
	query := db.Table("runs AS candidate").
		Joins("JOIN agent_sessions AS s ON s.id = candidate.session_id AND s.owner_id = candidate.owner_id")
	return claimableTurns(query, now, allowResume).
		Where("candidate.reverted_at IS NULL AND s.archived_at IS NULL").
		Where(`NOT EXISTS (
			SELECT 1 FROM runs AS earlier WHERE earlier.session_id = candidate.session_id AND earlier.reverted_at IS NULL
			AND earlier.sequence < candidate.sequence AND earlier.status IN ('QUEUED', 'RUNNING')
		)`).
		Where(`NOT EXISTS (
			SELECT 1 FROM project_locks AS pl WHERE pl.owner_id = candidate.owner_id
			AND pl.project_id = s.project_id AND pl.expires_at > ?
		)`, now)
}

func (r *ConversationStore) ClaimStep(ctx context.Context, targetRunID, leaseOwner string,
	now time.Time, leaseTTL time.Duration,
) (*run.Run, error) {
	if leaseTTL < 0 || leaseTTL > 0 && leaseOwner == "" {
		return nil, errors.New("a run lease requires an owner and positive TTL")
	}
	for range claimAttempts {
		var candidates []stepCandidate
		query := eligibleTurns(r.read.WithContext(ctx), now, leaseTTL > 0)
		if targetRunID != "" {
			query = query.Where("candidate.id = ?", targetRunID)
		}
		// An idle queue or a queue with only blocked sessions can skip the writer.
		probe := timing.Start(ctx, engineOf(r.db))
		err := query.Select("candidate.id, candidate.owner_id, s.project_id").
			Order("candidate.created_at, candidate.id").Limit(1).Find(&candidates).Error
		probe()
		if err != nil || len(candidates) == 0 {
			return nil, err
		}
		item, err := r.claimCandidate(ctx, candidates[0], leaseOwner, now, leaseTTL)
		if err != nil || item != nil {
			return item, err
		}
	}
	return nil, nil
}

func (r *ConversationStore) claimCandidate(ctx context.Context, candidate stepCandidate, leaseOwner string,
	now time.Time, leaseTTL time.Duration,
) (*run.Run, error) {
	var item *run.Run
	err := r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		item = nil
		if err := lockProject(tx, candidate.OwnerID, candidate.ProjectID); err != nil {
			if errors.Is(err, run.ErrProject) {
				return nil // The candidate's project was removed while this claim waited.
			}
			return err
		}
		var eligible int64
		if err := eligibleTurns(tx, now, leaseTTL > 0).Where("candidate.id = ? AND s.project_id = ?", candidate.ID, candidate.ProjectID).
			Count(&eligible).Error; err != nil || eligible == 0 {
			return err
		}
		var current row
		query := claimableTurns(tx.Model(&row{}), now, leaseTTL > 0).Where("id = ? AND reverted_at IS NULL", candidate.ID)
		err := lockRows(query.Select("status")).Take(&current).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		updates := map[string]any{"lease_owner": nil, "lease_expires_at": nil, "live_revision": nextLiveRevision()}
		if current.Status == run.Queued {
			updates["status"] = run.Running
			updates["started_at"] = gorm.Expr("COALESCE(started_at, ?)", now)
			updates["updated_at"] = now
		} else {
			// Discard partial output from the previous lease. Older checkpoints
			// stored their parts in the transcript column itself.
			updates["parts"] = gorm.Expr(`CASE WHEN checkpoint_parts IS NOT NULL THEN checkpoint_parts
				WHEN agent_messages IS NULL AND compacted_context IS NULL THEN NULL ELSE parts END`)
		}
		if leaseTTL != 0 {
			updates["lease_owner"], updates["lease_expires_at"] = leaseOwner, now.Add(leaseTTL)
		}
		if err := tx.Model(&row{}).Where("id = ?", candidate.ID).UpdateColumns(updates).Error; err != nil {
			return err
		}
		claimed, err := readStep(tx, candidate.ID)
		item = &claimed
		return err
	})
	if err != nil {
		return nil, err
	}
	return item, nil
}

func (r *ConversationStore) NextEligibleRun(ctx context.Context, ownerID, sessionID string) (*run.Run, error) {
	query := eligibleTurns(r.read.WithContext(ctx), time.Now().UTC(), true).
		Where("candidate.owner_id = ? AND candidate.session_id = ?", ownerID, sessionID)
	var records []row
	if err := query.Select("candidate.*, s.project_id").Order("candidate.sequence").Limit(1).Find(&records).Error; err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, nil
	}
	item := run.Run(records[0])
	return &item, nil
}

const claimedTurnProject = `(SELECT project_id FROM agent_sessions
	WHERE owner_id = runs.owner_id AND id = runs.session_id) AS project_id`

// ListEligibleRuns also finds steps whose dispatch was lost after yielding or admission.
func (r *ConversationStore) ListEligibleRuns(ctx context.Context, now time.Time, limit int) ([]run.Run, error) {
	var records []row
	err := eligibleTurns(r.read.WithContext(ctx), now, true).Select("candidate.id").
		Order("candidate.created_at, candidate.id").Limit(limit).Find(&records).Error
	items := make([]run.Run, 0, len(records))
	for _, record := range records {
		items = append(items, run.Run{ID: record.ID})
	}
	return items, err
}

func readStep(tx *gorm.DB, id string) (run.Run, error) {
	var record struct {
		Turn            row `gorm:"embedded"`
		CheckpointParts []byte
	}
	err := tx.Model(&row{}).Select("runs.*, "+claimedTurnProject).Take(&record, "runs.id = ?", id).Error
	item := run.Run(record.Turn)
	if err != nil || (len(record.CheckpointParts) == 0 && len(item.AgentMessages) == 0 && len(item.CompactedContext) == 0) {
		return item, err
	}
	parts := item.Parts
	if len(record.CheckpointParts) != 0 {
		if err := json.Unmarshal(record.CheckpointParts, &parts); err != nil {
			return item, err
		}
	}
	item.Checkpoint = &run.StepCheckpoint{
		StepIndex: item.StepIndex, Parts: parts, AgentMessages: item.AgentMessages, CompactedContext: item.CompactedContext,
		ContextTokens: item.ContextTokens, ContextWindow: item.ContextWindow, TokenUsage: item.TokenUsage,
	}
	return item, nil
}

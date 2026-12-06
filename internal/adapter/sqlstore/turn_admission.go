package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/timing"
)

func (r *ConversationStore) TurnAdmission(ctx context.Context, ownerID, sessionID string) (run.TurnAdmission, error) {
	var admission run.TurnAdmission
	var project projectSandboxColumns
	err := r.read.WithContext(ctx).Raw(`SELECT s.project_id, COALESCE(u.sandbox_policy, ''),
		EXISTS (SELECT 1 FROM ssh_servers WHERE owner_id = s.owner_id),
		p.ssh_server_id, p.sandbox_provider, p.sandbox_template, p.sandbox_timeout_seconds, p.sandbox_on_timeout
		FROM agent_sessions AS s JOIN users AS u ON u.id = s.owner_id
		LEFT JOIN projects AS p ON p.owner_id = s.owner_id AND p.id = s.project_id
		WHERE s.owner_id = ? AND s.id = ? AND s.archived_at IS NULL`, ownerID, sessionID).
		Row().Scan(&admission.ProjectID, &admission.Policy, &admission.HasPersonalSSH,
		&project.SSHServerID, &project.Provider, &project.Template, &project.TimeoutSeconds, &project.OnTimeout)
	if errors.Is(err, sql.ErrNoRows) {
		return run.TurnAdmission{}, run.ErrSession
	}
	if err != nil {
		return run.TurnAdmission{}, err
	}
	admission.Sandbox = project.config()
	return admission, nil
}

func (r *ConversationStore) Enqueue(ctx context.Context, item run.Run, firstTitle string, queue bool) (run.Run, error) {
	defer timing.Start(ctx, engineOf(r.db)+"_enqueue")()
	attachments, err := decodeRunAttachments(item.ID, item.Payload.Images)
	if err != nil {
		return item, err
	}
	err = r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		session, err := lockTurnSession(tx, item.OwnerID, item.SessionID)
		if err != nil {
			return err
		}
		if err := reserveTurnSequence(tx, session, item, firstTitle, queue); err != nil {
			return err
		}
		item.Sequence = session.TurnCount + 1
		if err := insertQueuedTurn(tx, item); err != nil {
			return err
		}
		return insertRunAttachments(tx, attachments)
	})
	return item, err
}

func (r *ConversationStore) EnqueueRetry(ctx context.Context, item run.Run, options run.RetryOptions) (run.Run, error) {
	defer timing.Start(ctx, engineOf(r.db)+"_enqueue_retry")()
	stored, err := r.readRetryAttachments(ctx, item)
	if err != nil {
		return item, err
	}
	err = r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		session, err := lockTurnSession(tx, item.OwnerID, item.SessionID)
		if err != nil {
			return err
		}
		return requeueFailedTurn(tx, session, &item, options, stored)
	})
	if err == nil && len(item.Payload.Images) != 0 {
		encodeRunAttachments(item.Payload.Images, stored)
	}
	return item, err
}

func (r *ConversationStore) readRetryAttachments(ctx context.Context, item run.Run) ([]runAttachmentRow, error) {
	db := r.read.WithContext(ctx)
	source := conversationTurns(db, item.OwnerID, item.SessionID).Select("id").Where("id = ?", item.RetryOf)
	var copied []runAttachmentRow
	err := db.Select("position", "content").Where("turn_id IN (?)", source).Find(&copied).Error
	return copied, err
}

func reserveTurnSequence(tx *gorm.DB, session sessionRow, item run.Run, firstTitle string, queue bool) error {
	if session.ProjectID != item.ProjectID {
		return run.ErrWorkspaceBusy
	}
	// The caller already holds the session lock. Read committed starts this
	// statement's snapshot after the lock was acquired and keeps the InnoDB
	// subquery a consistent read, so it does not lock rows in runs.
	active := conversationTurns(tx, item.OwnerID, session.ID).Select("COUNT(*)").Where("status IN ?", activeRunStatuses)
	limit := run.TurnAdmissionLimit(queue)
	result := sessionScope(tx, item.OwnerID).Where("id = ? AND (?) < ?", session.ID, active, limit).
		UpdateColumns(queuedSessionUpdates(session, item, firstTitle))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return run.CheckTurnAdmission(limit, queue)
	}
	return nil
}

type retryTurnRow struct {
	ID               string
	Sequence         int
	Status           run.Status
	Prompt           string
	Payload          []byte
	Parts            []byte
	CheckpointParts  []byte
	Steering         []byte
	AgentMessages    []byte
	CompactedContext []byte
	StepIndex        int
	ContextTokens    int
	ContextWindow    int
	TokenUsage       []byte
	CreatedAt        time.Time
	StartedAt        *time.Time
}

func requeueFailedTurn(tx *gorm.DB, session sessionRow, item *run.Run, retry run.RetryOptions, stored []runAttachmentRow) error {
	if err := checkTurnAdmission(tx, session, *item, false); err != nil {
		return err
	}
	var previous retryTurnRow
	err := lockRows(conversationTurns(tx, item.OwnerID, item.SessionID)).
		Select(`id, sequence, status, prompt, payload, parts, checkpoint_parts, steering,
			agent_messages, compacted_context, step_index, context_tokens, context_window, token_usage, created_at, started_at`).
		Take(&previous, "id = ?", item.RetryOf).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return run.ErrRetryTurn
	}
	if err != nil {
		return err
	}
	if err := describeSession(session).CheckRetry(previous.Sequence, previous.Status); err != nil {
		return err
	}
	var payload run.Payload
	if len(previous.Payload) != 0 {
		if err := json.Unmarshal(previous.Payload, &payload); err != nil {
			return err
		}
	}
	payload.Options = retry.Apply(payload.Options)
	if err := ensureRunAttachments(tx, previous.ID, payload.Images, stored); err != nil {
		return err
	}
	stripped := payload
	stripped.Images = slices.Clone(payload.Images)
	for i := range stripped.Images {
		stripped.Images[i].Data = ""
	}
	payloadJSON, err := json.Marshal(stripped)
	if err != nil {
		return err
	}
	parts, hasCheckpoint, err := restoredRetryParts(previous)
	if err != nil {
		return err
	}
	updates := map[string]any{
		"status": run.Queued, "policy": item.Policy, "backend": item.Backend, "payload": string(payloadJSON),
		"output": "", "lease_owner": nil, "lease_expires_at": nil, "stop_requested_at": nil,
		"live_context": nil, "updated_at": item.UpdatedAt, "live_revision": nextLiveRevision(),
	}
	if err := setRunJSON(updates, "parts", parts, len(parts) == 0); err != nil {
		return err
	}
	if hasCheckpoint {
		if err := setRunJSON(updates, "checkpoint_parts", parts, false); err != nil {
			return err
		}
	} else {
		updates["checkpoint_parts"] = nil
	}
	if err := requireRunningUpdate(conversationTurns(tx, item.OwnerID, item.SessionID).
		Where("id = ? AND status = ?", previous.ID, run.Failed).UpdateColumns(updates)); err != nil {
		return err
	}
	if err := sessionScope(tx, item.OwnerID).Where("id = ?", session.ID).UpdateColumn("updated_at", item.UpdatedAt).Error; err != nil {
		return err
	}
	return hydrateRetriedTurn(item, previous, payload, parts)
}

func restoredRetryParts(previous retryTurnRow) ([]run.TurnPart, bool, error) {
	if len(previous.CheckpointParts) != 0 {
		var parts []run.TurnPart
		if err := json.Unmarshal(previous.CheckpointParts, &parts); err != nil {
			return nil, false, err
		}
		return parts, true, nil
	}
	if len(previous.AgentMessages) == 0 && len(previous.CompactedContext) == 0 {
		return nil, false, nil
	}
	var parts []run.TurnPart
	if len(previous.Parts) != 0 {
		if err := json.Unmarshal(previous.Parts, &parts); err != nil {
			return nil, false, err
		}
		parts = slices.DeleteFunc(parts, func(part run.TurnPart) bool { return part.Kind == "failure" })
	}
	return parts, true, nil
}

func hydrateRetriedTurn(item *run.Run, previous retryTurnRow, payload run.Payload, parts []run.TurnPart) error {
	item.ID = previous.ID
	item.Sequence = previous.Sequence
	item.RetryOf = ""
	item.Prompt = previous.Prompt
	item.Payload = payload
	item.Status = run.Queued
	item.Output = ""
	item.Parts = parts
	item.StepIndex = previous.StepIndex
	item.ContextTokens = previous.ContextTokens
	item.ContextWindow = previous.ContextWindow
	item.CreatedAt = previous.CreatedAt
	item.StartedAt = previous.StartedAt
	if len(previous.Steering) != 0 {
		if err := json.Unmarshal(previous.Steering, &item.Steering); err != nil {
			return err
		}
	}
	if len(previous.TokenUsage) != 0 {
		var usage run.TokenUsage
		if err := json.Unmarshal(previous.TokenUsage, &usage); err != nil {
			return err
		}
		item.TokenUsage = &usage
	}
	return nil
}

func (r *ConversationStore) TakeQueued(ctx context.Context, owner, sessionID, id string,
	now time.Time,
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

func insertQueuedTurn(tx *gorm.DB, item run.Run) error {
	record := row(item)
	record.Payload.Images = slices.Clone(record.Payload.Images)
	for i := range record.Payload.Images {
		record.Payload.Images[i].Data = ""
	}
	return tx.Create(&record).Error
}

func queuedSessionUpdates(session sessionRow, item run.Run, firstTitle string) map[string]any {
	updates := map[string]any{"turn_count": session.TurnCount + 1, "updated_at": item.UpdatedAt}
	if title := describeSession(session).TitleAfterAppend(firstTitle); title != session.Title {
		updates["title"] = title
	}
	return updates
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
		previousTitle := session.Title
		if err := rewindSession(tx, &session); err != nil {
			return err
		}
		updates["turn_count"] = session.TurnCount
		updates["read_through"] = session.ReadThrough
		if session.Title != previousTitle {
			updates["title"] = session.Title
		}
	}
	return sessionScope(tx, session.OwnerID).Where("id = ?", session.ID).UpdateColumns(updates).Error
}

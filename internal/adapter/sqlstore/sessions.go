package sqlstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/timing"
)

type ConversationStore struct {
	pools
	latest latestTranscriptCache
}

type sessionRow struct {
	ID          string    `gorm:"primaryKey;index:idx_sessions_recent,priority:4,sort:desc"`
	OwnerID     string    `gorm:"not null;index:idx_sessions_recent,priority:1"`
	ProjectID   string    `gorm:"not null;default:''"`
	Title       string    `gorm:"not null"`
	TurnCount   int       `gorm:"not null"`
	CreatedAt   time.Time `gorm:"not null"`
	UpdatedAt   time.Time `gorm:"not null;index:idx_sessions_recent,priority:3,sort:desc"`
	Pinned      bool      `gorm:"not null;default:false;index:idx_sessions_recent,priority:2,sort:desc"`
	CustomTitle bool      `gorm:"not null;default:false"`
	ReadThrough int       `gorm:"not null;default:0"`
	ArchivedAt  *time.Time
	HasActive   bool `gorm:"->;-:migration"`
}

func (sessionRow) TableName() string { return "agent_sessions" }

func (r *ConversationStore) CreateSession(ctx context.Context, session run.Session) error {
	record := sessionRow{
		ID: session.ID, OwnerID: session.OwnerID, ProjectID: session.ProjectID, Title: session.Title,
		CustomTitle: session.CustomTitle, TurnCount: session.TurnCount,
		CreatedAt: session.CreatedAt, UpdatedAt: session.UpdatedAt, Pinned: session.Pinned,
	}
	db := r.db.WithContext(ctx)
	if session.ProjectID == "" {
		return db.Create(&record).Error
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var project projectRow
		err := tx.Select("id").Take(&project, "owner_id = ? AND id = ?", session.OwnerID, session.ProjectID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return run.ErrProject
		}
		if err != nil {
			return err
		}
		return tx.Create(&record).Error
	})
}

func sessionScope(db *gorm.DB, ownerID string) *gorm.DB {
	return db.Model(&sessionRow{}).Where("owner_id = ? AND archived_at IS NULL", ownerID)
}

func conversationTurns(db *gorm.DB, ownerID, sessionID string) *gorm.DB {
	return db.Model(&row{}).Where("owner_id = ? AND session_id = ? AND reverted_at IS NULL", ownerID, sessionID)
}

const sessionWithActivity = `agent_sessions.*, EXISTS (
	SELECT 1 FROM runs WHERE session_id = agent_sessions.id AND status IN ?
) AS has_active`

func withActivity(query *gorm.DB) *gorm.DB {
	return query.Select(sessionWithActivity, []run.Status{run.Queued, run.Running})
}

func describeSession(record sessionRow) run.Session {
	return run.Session{
		ID: record.ID, OwnerID: record.OwnerID, ProjectID: record.ProjectID, Title: record.Title,
		CustomTitle: record.CustomTitle, TurnCount: record.TurnCount,
		CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt, Pinned: record.Pinned,
		Active: record.HasActive, Unread: !record.HasActive && record.TurnCount > record.ReadThrough,
	}
}

func listRecentSessions(db *gorm.DB, ownerID string, projectID *string, limit int) ([]run.Session, error) {
	var records []sessionRow
	query := sessionScope(db, ownerID).
		Where("NOT EXISTS (SELECT 1 FROM pin_agents WHERE pin_agents.session_id = agent_sessions.id)")
	if projectID != nil {
		query = query.Where("project_id = ?", *projectID)
	}
	err := withActivity(query).
		Order("pinned DESC, updated_at DESC, id DESC").Limit(limit).Find(&records).Error
	sessions := make([]run.Session, len(records))
	for i, record := range records {
		sessions[i] = describeSession(record)
	}
	return sessions, err
}

func (r *ConversationStore) SessionProject(ctx context.Context, ownerID, sessionID string) (string, error) {
	return sessionProject(r.read.WithContext(ctx), ownerID, sessionID)
}

func sessionProject(db *gorm.DB, ownerID, sessionID string) (string, error) {
	var record sessionRow
	err := sessionScope(db, ownerID).Select("project_id").Take(&record, "id = ?", sessionID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", run.ErrSession
	}
	return record.ProjectID, err
}

func (r *ConversationStore) Transcript(ctx context.Context, ownerID, sessionID string, limit int) (*run.Transcript, error) {
	return r.transcript(ctx, ownerID, sessionID, transcriptWindow{limit: limit})
}

type transcriptWindow struct {
	limit  int
	before int
	paged  bool
}

// Keep JSON as bytes until the read transaction has released its connection.
type transcriptRow struct {
	Run             row `gorm:"embedded"`
	Payload         []byte
	Steering        []byte
	Parts           []byte
	TokenUsage      []byte
	LiveContextJSON []byte                `gorm:"column:live_context"`
	LiveSteering    []run.SteeringMessage `gorm:"-"`
}

func (record *transcriptRow) turn() (run.Run, error) {
	turn := run.Run(record.Run)
	for _, field := range []struct {
		data []byte
		dest any
	}{
		{record.Payload, &turn.Payload},
		{record.Steering, &turn.Steering},
		{record.Parts, &turn.Parts},
		{record.TokenUsage, &turn.TokenUsage},
		{record.LiveContextJSON, &turn.LiveContext},
	} {
		if len(field.data) != 0 {
			if err := json.Unmarshal(field.data, field.dest); err != nil {
				return run.Run{}, fmt.Errorf("decode transcript turn %s: %w", turn.ID, err)
			}
		}
	}
	if len(record.LiveSteering) != 0 {
		turn.Steering = record.LiveSteering
	}
	return turn, nil
}

func (r *ConversationStore) transcript(ctx context.Context, ownerID, sessionID string, window transcriptWindow) (*run.Transcript, error) {
	var result *run.Transcript
	var turns []transcriptRow
	var earlier transcriptRow
	err := transcriptReadTransaction(r.read.WithContext(ctx), func(tx *gorm.DB) error {
		readState := transcriptState
		if window.paged && window.before == 0 {
			readState = transcriptSyncState
		}
		state, err := readState(tx, ownerID, sessionID)
		if err != nil || state == nil {
			return err
		}
		result = &run.Transcript{TranscriptState: *state}
		turns, err = readTranscriptWindow(conversationTurns(tx, ownerID, sessionID), window, result, &earlier)
		if err != nil {
			return err
		}
		if state.Sync != nil && state.Sync.RunningID != "" {
			result.RunningRevision = pageRunningRevision(state.Sync, turns, earlier.Run)
		}
		return hydrateTranscriptSteering(tx, turns, &earlier)
	})
	if err != nil || result == nil {
		return nil, err
	}
	return decodeTranscriptPage(ctx, result, turns, earlier)
}

func decodeTranscriptPage(ctx context.Context, result *run.Transcript, turns []transcriptRow,
	earlier transcriptRow,
) (*run.Transcript, error) {
	slices.Reverse(turns)
	var err error
	result.Turns, err = decodeTranscriptRows(ctx, turns)
	if err == nil && earlier.Run.ID != "" {
		turn, decodeErr := earlier.turn()
		result.EarlierTurn, err = &turn, decodeErr
	}
	return result, err
}

func pageRunningRevision(state *run.TranscriptSyncState, turns []transcriptRow, earlier row) string {
	if earlier.Status == run.Running && earlier.ID == state.RunningID {
		return run.Run(earlier).DatabaseRevision()
	}
	for _, turn := range turns {
		if turn.Run.Status == run.Running && turn.Run.ID == state.RunningID {
			return run.Run(turn.Run).DatabaseRevision()
		}
	}
	// The running turn can be outside both the page and the earlier-turn slot.
	return state.DatabaseRevision()
}

func readTranscriptWindow(query *gorm.DB, window transcriptWindow, result *run.Transcript,
	earlier *transcriptRow,
) ([]transcriptRow, error) {
	if window.paged {
		if window.before != 0 {
			query = query.Session(&gorm.Session{}).Where("sequence < ?", window.before)
		}
		turns, before, err := readTranscriptPage(query.Session(&gorm.Session{}))
		result.NextBeforeSequence = before
		if err != nil || window.before != 0 || !needsEarlierTranscriptTurn(turns, before) {
			return turns, nil
		}
		err = readEarlierTranscriptTurn(query, before, earlier)
		return turns, err
	}
	if window.limit > 0 {
		query = query.Limit(window.limit)
	}
	var turns []transcriptRow
	err := transcriptQuery(query).Order("sequence DESC").Find(&turns).Error
	return turns, err
}

func needsEarlierTranscriptTurn(turns []transcriptRow, before int) bool {
	return before != 0 && !slices.ContainsFunc(turns, func(turn transcriptRow) bool { return turn.Run.StartedAt != nil })
}

func transcriptQuery(query *gorm.DB) *gorm.DB {
	return query.Select(`id, owner_id, session_id, sequence, policy, backend, prompt,
		status, output, steering, parts, context_tokens, context_window, token_usage, created_at, started_at, updated_at,
		payload, live_revision, live_context`)
}

func decodeTranscriptRows(ctx context.Context, turns []transcriptRow) ([]run.Run, error) {
	defer timing.Start(ctx, "transcript_json")()
	result := make([]run.Run, len(turns))
	for i := range turns {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		turn, err := turns[i].turn()
		if err != nil {
			return nil, err
		}
		result[i] = turn
	}
	return result, nil
}

func (r *ConversationStore) UpdateSession(ctx context.Context, ownerID, sessionID string, changes run.SessionChanges) (run.Session, error) {
	var record sessionRow
	err := r.transaction(ctx, func(tx *gorm.DB) error {
		updates := make(map[string]any)
		if changes.Title != nil {
			updates["title"] = *changes.Title
			updates["custom_title"] = true
		}
		if changes.Pinned != nil {
			updates["pinned"] = *changes.Pinned
		}
		if len(updates) > 0 {
			if err := sessionScope(tx, ownerID).Where("id = ?", sessionID).UpdateColumns(updates).Error; err != nil {
				return err
			}
		}
		err := withActivity(sessionScope(tx, ownerID)).First(&record, "id = ?", sessionID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return run.ErrSession
		}
		return err
	})
	return describeSession(record), err
}

func (r *ConversationStore) ArchiveSession(ctx context.Context, ownerID, sessionID string, now time.Time) error {
	return r.transaction(ctx, func(tx *gorm.DB) error {
		var record sessionRow
		pinAgents := tx.Model(&pinAgentRow{}).Select("1").Where("owner_id = ? AND session_id = ?", ownerID, sessionID)
		err := withActivity(sessionScope(tx, ownerID)).Where("NOT EXISTS (?)", pinAgents).First(&record, "id = ?", sessionID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return run.ErrSession
		}
		if err != nil {
			return err
		}
		if describeSession(record).Active {
			return run.ErrActiveRun
		}
		return sessionScope(tx, ownerID).Where("id = ?", sessionID).UpdateColumn("archived_at", now).Error
	})
}

func (r *ConversationStore) MarkSessionRead(ctx context.Context, ownerID, sessionID string, through int, throughID string) error {
	db := r.db.WithContext(ctx)
	seen := conversationTurns(db, ownerID, sessionID).Select("1").
		Where("sequence = ? AND status IN ?", through, []run.Status{run.Succeeded, run.Failed, run.Stopped})
	if throughID != "" {
		seen = seen.Where("id = ?", throughID)
	}
	return sessionScope(db, ownerID).Where("id = ? AND read_through < ?", sessionID, through).
		Where("EXISTS (?)", seen).UpdateColumn("read_through", through).Error
}

func (r *ConversationStore) AdoptLegacy(ctx context.Context, ownerID string) (int, error) {
	var count int
	err := r.transaction(ctx, func(tx *gorm.DB) error {
		if err := tx.First(&userRow{}, "id = ?", ownerID).Error; err != nil {
			return err
		}
		var records []row
		if err := tx.Where("owner_id IS NULL OR owner_id = ''").Find(&records).Error; err != nil {
			return err
		}
		for _, record := range records {
			session := sessionRow{
				ID: record.ID, OwnerID: ownerID, Title: "Imported run", TurnCount: 1,
				CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt, ReadThrough: 1,
			}
			if err := tx.Create(&session).Error; err != nil {
				return err
			}
			status := record.Status
			if status == run.Queued || status == run.Running {
				status = run.Failed
			}
			if err := tx.Model(&record).Updates(map[string]any{
				"owner_id": ownerID, "session_id": session.ID, "sequence": 1,
				"status": status, "updated_at": record.UpdatedAt,
			}).Error; err != nil {
				return err
			}
		}
		count = len(records)
		return nil
	})
	return count, err
}

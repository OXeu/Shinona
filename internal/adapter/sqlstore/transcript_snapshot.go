package sqlstore

import (
	"context"
	"database/sql"
	"errors"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
)

var errTranscriptSnapshotChanged = errors.New("transcript changed since preflight")

func (r *ConversationStore) latestTranscriptState(ctx context.Context, owner, session string) (*run.TranscriptState, error) {
	if state, ok := run.TranscriptStateFromContext(ctx, owner, session); ok {
		return state, nil
	}
	return r.TranscriptSyncState(ctx, owner, session)
}

func guardTranscriptTurns(db, turns *gorm.DB, state *run.TranscriptState) *gorm.DB {
	if state == nil {
		return turns
	}
	return turns.Session(&gorm.Session{}).Where("EXISTS (?)", transcriptSnapshotGuard(db, state))
}

// Attach the guard to the first turn query so it validates the preflight in
// the same snapshot as the loaded rows. The revision covers session summary
// changes. Active counters and the running revision also cover worker writes.
func transcriptSnapshotGuard(db *gorm.DB, state *run.TranscriptState) *gorm.DB {
	sync := state.Sync
	owner, session := state.Session.OwnerID, state.Session.ID
	guard := db.Table("agent_sessions AS s").Select("1").
		Joins("JOIN users AS u ON u.id = s.owner_id").
		Joins("LEFT JOIN session_list_revisions AS rev ON rev.owner_id = s.owner_id").
		Where("s.owner_id = ? AND s.id = ? AND s.archived_at IS NULL", owner, session).
		Where("COALESCE(rev.revision, 0) = ? AND COALESCE(u.sandbox_policy, '') = ?", sync.SnapshotRevision, sync.SavedPolicy).
		Where("EXISTS (SELECT 1 FROM ssh_servers WHERE owner_id = s.owner_id) = ?", sync.HasPersonalSSH)
	active := conversationTurns(db, owner, session).Where("status IN ?", activeRunStatuses)
	if !state.Session.Active {
		return guard.Where("NOT EXISTS (?)", active.Select("1"))
	}
	counts := active.Select("COUNT(*)").Having(`COUNT(*) = ? AND COALESCE(SUM(sequence), 0) = ?
		AND COALESCE(SUM(CASE WHEN status = 'RUNNING' THEN 1 ELSE 0 END), 0) = ?`,
		sync.QueuedCount+sync.RunningCount, sync.ActiveSeqSum, sync.RunningCount)
	guard = guard.Where("EXISTS (?)", counts)
	if sync.RunningID != "" {
		first := conversationTurns(db, owner, session).Where("status = ?", run.Running).
			Select("id, COALESCE(live_revision, 0) AS revision").Order("sequence, id").Limit(1)
		guard = guard.Where("EXISTS (SELECT 1 FROM (?) AS running WHERE running.id = ? AND running.revision = ?)",
			first, sync.RunningID, sync.LiveRevision)
	}
	return guard
}

func checkEmptyTranscriptSnapshot(db *gorm.DB, state *run.TranscriptState) error {
	turns := conversationTurns(db, state.Session.OwnerID, state.Session.ID).Select("1")
	guard := transcriptSnapshotGuard(db, state).Where("NOT EXISTS (?)", turns)
	var matches bool
	if err := db.Raw("SELECT EXISTS (?)", guard).Row().Scan(&matches); err != nil {
		return err
	}
	if !matches {
		return errTranscriptSnapshotChanged
	}
	return nil
}

func transcriptReadTransaction(db *gorm.DB, read func(*gorm.DB) error) error {
	if engineOf(db) == engineSQLite {
		return db.Transaction(read)
	}
	return db.Transaction(read, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
}

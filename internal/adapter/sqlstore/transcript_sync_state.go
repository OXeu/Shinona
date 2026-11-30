package sqlstore

import (
	"context"
	"database/sql"
	"errors"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
)

// Read only metadata. Active counts and sequence sums catch queue changes even
// when consecutive writes share a timestamp and the visible head stays unchanged.
const transcriptSyncStateQuery = `SELECT ` + transcriptSummaryColumns + `,
	COALESCE((SELECT id FROM runs WHERE owner_id = agent_sessions.owner_id AND session_id = agent_sessions.id
		AND reverted_at IS NULL ORDER BY sequence DESC LIMIT 1), ''),
	COALESCE(counts.queued_count, 0), COALESCE(counts.running_count, 0), COALESCE(counts.active_seq_sum, 0),
	COALESCE(running.id, ''), COALESCE(running.live_revision, 0), COALESCE(users.sandbox_policy, ''),
	EXISTS (SELECT 1 FROM ssh_servers WHERE owner_id = agent_sessions.owner_id), COALESCE(revisions.revision, 0)
	FROM agent_sessions JOIN users ON users.id = agent_sessions.owner_id
	LEFT JOIN session_list_revisions AS revisions ON revisions.owner_id = agent_sessions.owner_id
	CROSS JOIN (
		SELECT SUM(CASE WHEN status = 'QUEUED' THEN 1 ELSE 0 END) AS queued_count,
			SUM(CASE WHEN status = 'RUNNING' THEN 1 ELSE 0 END) AS running_count,
			COALESCE(SUM(sequence), 0) AS active_seq_sum
		FROM runs WHERE owner_id = ? AND session_id = ? AND reverted_at IS NULL AND status IN ('QUEUED', 'RUNNING')
	) AS counts
	LEFT JOIN (
		SELECT id, live_revision FROM runs
		WHERE owner_id = ? AND session_id = ? AND reverted_at IS NULL AND status = 'RUNNING'
		ORDER BY sequence, id LIMIT 1
	) AS running ON 1 = 1
	WHERE agent_sessions.owner_id = ? AND agent_sessions.id = ? AND agent_sessions.archived_at IS NULL`

func (r *ConversationStore) TranscriptSyncState(ctx context.Context, owner, id string) (*run.TranscriptState, error) {
	return transcriptSyncState(r.read.WithContext(ctx), owner, id)
}

func transcriptSyncState(db *gorm.DB, owner, id string) (*run.TranscriptState, error) {
	session := sessionRow{ID: id, OwnerID: owner}
	state := run.TranscriptState{Sync: new(run.TranscriptSyncState)}
	sync := state.Sync
	err := db.Raw(transcriptSyncStateQuery, owner, id, owner, id, owner, id).Row().Scan(
		&session.ProjectID, &session.Title, &session.TurnCount, &session.CreatedAt, &session.UpdatedAt,
		&session.Pinned, &session.CustomTitle, &session.ReadThrough, &state.HeadID,
		&sync.QueuedCount, &sync.RunningCount, &sync.ActiveSeqSum,
		&sync.RunningID, &sync.LiveRevision, &sync.SavedPolicy, &sync.HasPersonalSSH, &sync.SnapshotRevision,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	session.HasActive = sync.QueuedCount > 0 || sync.RunningCount > 0
	sync.ReadThrough = session.ReadThrough
	state.Session = describeSession(session)
	return &state, nil
}

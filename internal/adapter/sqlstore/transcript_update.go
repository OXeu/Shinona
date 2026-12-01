package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/timing"
)

const transcriptBatchBytes = 4 << 20

const transcriptStoredBytes = "COALESCE(stored_bytes, 0)"

// readTranscriptPage reads bodies in descending order and stops after the first
// row outside the page. JSON decoding happens after the snapshot is released.
func readTranscriptPage(query *gorm.DB) (_ []transcriptRow, _ int, err error) {
	limit := run.TranscriptPageSize
	rows, err := transcriptQuery(query).Order("sequence DESC").Limit(limit + 1).Rows()
	if err != nil {
		return nil, 0, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	remaining := transcriptBatchBytes
	var page []transcriptRow
	for rows.Next() {
		if len(page) == limit {
			return page, page[len(page)-1].Run.Sequence, nil
		}
		var record transcriptRow
		if err := record.scan(rows); err != nil {
			return nil, 0, err
		}
		size := len(record.Run.Prompt) + len(record.Run.Output) + len(record.Payload) +
			len(record.Steering) + len(record.Parts) + len(record.TokenUsage) + len(record.LiveContextJSON)
		// An oversized first turn still gets a page of its own.
		if len(page) != 0 && size > remaining {
			return page, page[len(page)-1].Run.Sequence, nil
		}
		remaining -= size
		page = append(page, record)
	}
	return page, 0, rows.Err()
}

func (record *transcriptRow) scan(rows *sql.Rows) error {
	turn := &record.Run
	var policy, backend, output sql.NullString
	var sequence, tokens, window, revision sql.NullInt64
	err := rows.Scan(
		&turn.ID, &turn.OwnerID, &turn.SessionID, &sequence, &policy, &backend, &turn.Prompt,
		&turn.Status, &output, &record.Steering, &record.Parts, &tokens, &window, &record.TokenUsage,
		&turn.CreatedAt, &turn.StartedAt, &turn.UpdatedAt, &record.Payload, &revision, &record.LiveContextJSON,
	)
	turn.Policy, turn.Backend, turn.Output = sandbox.Policy(policy.String), backend.String, output.String
	turn.Sequence, turn.ContextTokens, turn.ContextWindow = int(sequence.Int64), int(tokens.Int64), int(window.Int64)
	turn.LiveRevision = revision.Int64
	return err
}

func readEarlierTranscriptTurn(query *gorm.DB, before int, earlier *transcriptRow) error {
	err := transcriptQuery(query).Where("started_at IS NOT NULL AND sequence < ?", before).
		Order("sequence DESC").Take(earlier).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	return err
}

type transcriptVersion struct {
	run.TurnVersion
	Sequence     int
	Size         int64
	Started      bool
	LiveRevision int64
}

func (v transcriptVersion) needsSync(query run.TranscriptUpdateQuery) bool {
	return needsTranscriptSync(v.TurnVersion, v.LiveRevision, query)
}

func needsTranscriptSync(version run.TurnVersion, liveRevision int64, query run.TranscriptUpdateQuery) bool {
	skipID := query.SkipRunningID
	if version.Status == run.Running && query.SkipRunningRevision != "" {
		skipID = ""
		if (run.Run{ID: version.ID, LiveRevision: liveRevision}).DatabaseRevision() == query.SkipRunningRevision {
			skipID = version.ID
		}
	}
	return version.NeedsSync(query.Known, skipID)
}

// readTranscriptVersions selects a contiguous suffix of the latest page
// before any turn bodies are loaded.
func readTranscriptVersions(query *gorm.DB) (_ []transcriptVersion, _ int, err error) {
	limit := run.TranscriptPageSize
	const columns = "id, sequence, updated_at, status, " + transcriptStoredBytes + ", started_at IS NOT NULL, COALESCE(live_revision, 0)"
	rows, err := query.Select(columns).
		Order("sequence DESC").Limit(limit + 1).Rows()
	if err != nil {
		return nil, 0, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	remaining := int64(transcriptBatchBytes)
	var versions []transcriptVersion
	for rows.Next() {
		var version transcriptVersion
		err := rows.Scan(&version.ID, &version.Sequence, &version.UpdatedAt, &version.Status,
			&version.Size, &version.Started, &version.LiveRevision)
		if err != nil {
			return nil, 0, err
		}
		// Always admit the first turn, including one that exceeds the page budget.
		if len(versions) == limit || (len(versions) != 0 && version.Size > remaining) {
			return versions, versions[len(versions)-1].Sequence, nil
		}
		remaining -= version.Size
		versions = append(versions, version)
	}
	return versions, 0, rows.Err()
}

func readEarlierTurnVersion(query *gorm.DB, page []transcriptVersion, before int) (*transcriptVersion, error) {
	if before == 0 || slices.ContainsFunc(page, func(turn transcriptVersion) bool { return turn.Started }) {
		return nil, nil
	}
	var turn transcriptVersion
	err := query.Select("id", "updated_at", "status", "live_revision").Where("started_at IS NOT NULL AND sequence < ?", before).
		Order("sequence DESC").Take(&turn).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &turn, nil
}

func (r *ConversationStore) TranscriptUpdate(ctx context.Context, owner, id string,
	query run.TranscriptUpdateQuery,
) (*run.TranscriptUpdate, error) {
	if len(query.Known) == 0 {
		page, err := r.TranscriptPage(ctx, owner, id, 0)
		if err != nil || page == nil {
			return nil, err
		}
		return updateFromPage(*page, query), nil
	}
	key := latestTranscriptKey{owner: owner, session: id}
	cached := r.latest.get(key)
	state, haveState := run.TranscriptStateFromContext(ctx, owner, id)
	if !haveState && cached != nil {
		var err error
		state, err = r.TranscriptSyncState(ctx, owner, id)
		if err != nil {
			return nil, err
		}
		haveState = true
	}
	if cached != nil && r.matchesLatestPage(state, cached) {
		defer timing.Start(ctx, "transcript_cache_hit")()
		update := updateFromPage(run.Transcript{
			TranscriptState: *state, Turns: cached.turns, NextBeforeSequence: cached.next, EarlierTurn: cached.earlier,
		}, query)
		update.ChangedTurns = cloneTranscriptTurns(update.ChangedTurns)
		if update.LastOptions != nil {
			update.LastOptions.MCPServers = slices.Clone(update.LastOptions.MCPServers)
			update.LastOptions.Tools = slices.Clone(update.LastOptions.Tools)
		}
		return update, nil
	}
	if haveState && state == nil {
		return nil, nil
	}
	update, err := r.readTranscriptUpdate(ctx, owner, id, query, state)
	if errors.Is(err, errTranscriptSnapshotChanged) {
		return r.readTranscriptUpdate(ctx, owner, id, query, nil)
	}
	return update, err
}

func updateFromPage(page run.Transcript, query run.TranscriptUpdateQuery) *run.TranscriptUpdate {
	update := &run.TranscriptUpdate{
		TranscriptState: page.TranscriptState, Versions: make([]run.TurnVersion, 0, len(page.Turns)),
		NextBeforeSequence: page.NextBeforeSequence, LastOptions: page.LastOptions(), RunningRevision: page.RunningRevision,
	}
	if len(query.Known) == 0 {
		update.ChangedTurns = page.Turns
	}
	if turn := page.EarlierTurn; turn != nil && query.IncludeEarlierTurn {
		version := run.TurnVersion{ID: turn.ID, UpdatedAt: turn.UpdatedAt, Status: turn.Status}
		update.EarlierTurn = &version
		if needsTranscriptSync(version, turn.LiveRevision, query) {
			update.ChangedTurns = append([]run.Run{*turn}, update.ChangedTurns...)
		}
	}
	for _, turn := range page.Turns {
		version := run.TurnVersion{ID: turn.ID, UpdatedAt: turn.UpdatedAt, Status: turn.Status}
		update.Versions = append(update.Versions, version)
		if len(query.Known) > 0 && needsTranscriptSync(version, turn.LiveRevision, query) {
			update.ChangedTurns = append(update.ChangedTurns, turn)
		}
	}
	return update
}

func (r *ConversationStore) readTranscriptUpdate(ctx context.Context, owner, id string,
	query run.TranscriptUpdateQuery, preflight *run.TranscriptState,
) (*run.TranscriptUpdate, error) {
	var update *run.TranscriptUpdate
	var changed []transcriptRow
	var latest []byte
	// Keep the versions, cursor, and required bodies in the same read snapshot.
	err := transcriptReadTransaction(r.read.WithContext(ctx), func(tx *gorm.DB) error {
		state := preflight
		if state == nil {
			var err error
			state, err = transcriptSyncState(tx, owner, id)
			if err != nil || state == nil {
				return err
			}
		}
		update = &run.TranscriptUpdate{TranscriptState: *state, RunningRevision: state.Sync.DatabaseRevision()}
		if state.HeadID == "" {
			if preflight != nil {
				return checkEmptyTranscriptSnapshot(tx, state)
			}
			return nil
		}
		turns := func() *gorm.DB { return conversationTurns(tx, owner, id) }
		versions := turns()
		if preflight != nil {
			versions = versions.Where("EXISTS (?)", transcriptSnapshotGuard(tx, preflight))
		}
		var err error
		changed, err = readChangedTurns(turns, versions, update, query)
		if err != nil || len(update.Versions) == 0 {
			return err
		}
		if len(changed) == 0 || changed[len(changed)-1].Run.ID != state.HeadID {
			var record struct{ Payload []byte }
			if err := turns().Select("payload").Take(&record, "id = ?", state.HeadID).Error; err != nil {
				return err
			}
			latest, update.LastOptions = record.Payload, new(run.Options)
		}
		return hydrateTranscriptSteering(tx, changed, nil)
	})
	if err != nil {
		return nil, err
	}
	if update == nil || len(update.Versions) == 0 {
		return update, nil
	}
	if err := decodeTranscriptUpdate(ctx, update, changed, latest); err != nil {
		return nil, err
	}
	return update, nil
}

func decodeTranscriptUpdate(ctx context.Context, update *run.TranscriptUpdate, changed []transcriptRow, latest []byte) error {
	if len(changed) != 0 {
		turns, err := decodeTranscriptRows(ctx, changed)
		if err != nil {
			return err
		}
		update.ChangedTurns = turns
	}
	if update.LastOptions == nil {
		update.LastOptions = &update.ChangedTurns[len(update.ChangedTurns)-1].Payload.Options
		return nil
	}
	if len(latest) == 0 {
		return nil
	}
	var payload run.Payload
	if err := json.Unmarshal(latest, &payload); err != nil {
		return err
	}
	*update.LastOptions = payload.Options
	return nil
}

func readChangedTurns(turns func() *gorm.DB, versionQuery *gorm.DB, update *run.TranscriptUpdate,
	query run.TranscriptUpdateQuery,
) ([]transcriptRow, error) {
	versions, cursor, err := readTranscriptVersions(versionQuery)
	if err != nil {
		return nil, err
	}
	if len(versions) == 0 || versions[0].ID != update.HeadID {
		return nil, errTranscriptSnapshotChanged
	}
	update.NextBeforeSequence = cursor
	update.Versions = make([]run.TurnVersion, 0, len(versions))
	ids := make([]string, 0, len(versions))
	consider := func(version transcriptVersion) {
		if version.Status == run.Running && version.ID == update.Sync.RunningID {
			update.RunningRevision = (run.Run{ID: version.ID, LiveRevision: version.LiveRevision}).DatabaseRevision()
		}
		if version.needsSync(query) {
			ids = append(ids, version.ID)
		}
	}
	if query.IncludeEarlierTurn {
		earlier, err := readEarlierTurnVersion(turns(), versions, cursor)
		if err != nil {
			return nil, err
		}
		if earlier != nil {
			update.EarlierTurn = &earlier.TurnVersion
			consider(*earlier)
		}
	}
	for _, row := range slices.Backward(versions) {
		update.Versions = append(update.Versions, row.TurnVersion)
		consider(row)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	var changed []transcriptRow
	err = transcriptQuery(turns()).Where("id IN ?", ids).Order("sequence ASC").Find(&changed).Error
	return changed, err
}

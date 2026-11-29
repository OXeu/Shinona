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

// SQLite can read the byte counts of text and blob values from record headers.
const transcriptStoredBytes = `coalesce(octet_length(prompt), 0) + coalesce(octet_length(output), 0)
	+ coalesce(octet_length(parts), 0) + coalesce(octet_length(steering), 0)
	+ coalesce(octet_length(payload), 0) + coalesce(octet_length(token_usage), 0)`

// readTranscriptPage reads bodies in descending order and stops after the first
// row outside the page. JSON decoding happens after the snapshot is released.
func readTranscriptPage(query *gorm.DB) (_ []transcriptRow, _ int, err error) {
	limit := run.LiveLatestPage.Limit()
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
			len(record.Steering) + len(record.Parts) + len(record.TokenUsage)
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
	var sequence, tokens, window sql.NullInt64
	err := rows.Scan(
		&turn.ID, &turn.OwnerID, &turn.SessionID, &sequence, &policy, &backend, &turn.Prompt,
		&turn.Status, &output, &record.Steering, &record.Parts, &tokens, &window, &record.TokenUsage,
		&turn.CreatedAt, &turn.StartedAt, &turn.UpdatedAt, &record.Payload,
	)
	turn.Policy, turn.Backend, turn.Output = sandbox.Policy(policy.String), backend.String, output.String
	turn.Sequence, turn.ContextTokens, turn.ContextWindow = int(sequence.Int64), int(tokens.Int64), int(window.Int64)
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
	Sequence int
	Size     int64
	Started  bool
}

// readTranscriptVersions selects a contiguous suffix of the requested
// window before any turn bodies are loaded.
func readTranscriptVersions(query *gorm.DB, window run.LiveTranscriptWindow) (_ []transcriptVersion, _ int, err error) {
	limit := window.Limit()
	rows, err := query.Select("id, sequence, updated_at, status, " + transcriptStoredBytes + ", started_at IS NOT NULL").
		Order("sequence DESC").Limit(limit + 1).Rows()
	if err != nil {
		return nil, 0, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	remaining := int64(transcriptBatchBytes)
	var versions []transcriptVersion
	for rows.Next() {
		var version transcriptVersion
		if err := rows.Scan(&version.ID, &version.Sequence, &version.UpdatedAt, &version.Status, &version.Size, &version.Started); err != nil {
			return nil, 0, err
		}
		// Always admit the first turn, including one that exceeds the page budget.
		pageFull := window != run.LiveFullHistory && len(versions) != 0 && version.Size > remaining
		if len(versions) == limit || pageFull {
			if window == run.LiveFullHistory {
				return nil, 0, run.ErrTranscriptExportLimit
			}
			return versions, versions[len(versions)-1].Sequence, nil
		}
		remaining -= version.Size
		versions = append(versions, version)
	}
	return versions, 0, rows.Err()
}

func readEarlierTurnVersion(query *gorm.DB, page []transcriptVersion, before int) (*run.TurnVersion, error) {
	if before == 0 || slices.ContainsFunc(page, func(turn transcriptVersion) bool { return turn.Started }) {
		return nil, nil
	}
	var turn run.TurnVersion
	err := query.Select("id", "updated_at", "status").Where("started_at IS NOT NULL AND sequence < ?", before).
		Order("sequence DESC").Take(&turn).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &turn, nil
}

func (r *ConversationStore) TranscriptUpdate(ctx context.Context, owner, id string, window run.LiveTranscriptWindow,
	known map[string]run.TurnVersion,
) (*run.TranscriptUpdate, error) {
	if window != run.LiveFullHistory {
		if len(known) == 0 {
			page, err := r.TranscriptPage(ctx, owner, id, 0)
			if err != nil || page == nil {
				return nil, err
			}
			return updateFromPage(*page, window, known), nil
		}
		key := latestTranscriptKey{owner: owner, session: id}
		if cached := r.latest.get(key); cached != nil {
			state, hit, err := r.cachedTranscriptState(ctx, key, cached)
			if err != nil || (hit && state == nil) {
				return nil, err
			}
			if hit {
				defer timing.Start(ctx, "transcript_cache_hit")()
				update := updateFromPage(run.Transcript{
					TranscriptState: *state, Turns: cached.turns, NextBeforeSequence: cached.next, EarlierTurn: cached.earlier,
				}, window, known)
				update.ChangedTurns = cloneTranscriptTurns(update.ChangedTurns)
				if update.LastOptions != nil {
					update.LastOptions.MCPServers = slices.Clone(update.LastOptions.MCPServers)
				}
				return update, nil
			}
		}
	}
	return r.readTranscriptUpdate(ctx, owner, id, window, known)
}

func updateFromPage(page run.Transcript, window run.LiveTranscriptWindow, known map[string]run.TurnVersion) *run.TranscriptUpdate {
	update := &run.TranscriptUpdate{Session: page.Session, Versions: make([]run.TurnVersion, 0, len(page.Turns)),
		NextBeforeSequence: page.NextBeforeSequence, LastOptions: page.LastOptions()}
	if len(known) == 0 {
		update.ChangedTurns = page.Turns
	}
	if turn := page.EarlierTurn; turn != nil && window == run.LiveLatestPageWithEarlierTurn {
		version := run.TurnVersion{ID: turn.ID, UpdatedAt: turn.UpdatedAt, Status: turn.Status}
		update.EarlierTurn = &version
		if version.NeedsSync(known) {
			update.ChangedTurns = append([]run.Run{*turn}, update.ChangedTurns...)
		}
	}
	for _, turn := range page.Turns {
		version := run.TurnVersion{ID: turn.ID, UpdatedAt: turn.UpdatedAt, Status: turn.Status}
		update.Versions = append(update.Versions, version)
		if len(known) > 0 && version.NeedsSync(known) {
			update.ChangedTurns = append(update.ChangedTurns, turn)
		}
	}
	return update
}

func (r *ConversationStore) readTranscriptUpdate(ctx context.Context, owner, id string, window run.LiveTranscriptWindow,
	known map[string]run.TurnVersion,
) (*run.TranscriptUpdate, error) {
	var update *run.TranscriptUpdate
	var changed []transcriptRow
	var options []byte
	// Keep the versions, cursor, and required bodies in the same read snapshot.
	err := r.read.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		state, err := transcriptState(ctx, tx.Statement.ConnPool, owner, id)
		if err != nil || state == nil {
			return err
		}
		update = &run.TranscriptUpdate{Session: state.Session}
		turns := func() *gorm.DB { return conversationTurns(tx, owner, id) }
		versions, cursor, err := readTranscriptVersions(turns(), window)
		if err != nil {
			return err
		}
		if len(versions) == 0 {
			return nil
		}
		update.NextBeforeSequence = cursor
		update.Versions = make([]run.TurnVersion, 0, len(versions))
		ids := make([]string, 0, len(versions))
		if window == run.LiveLatestPageWithEarlierTurn {
			earlier, err := readEarlierTurnVersion(turns(), versions, cursor)
			if err != nil {
				return err
			}
			update.EarlierTurn = earlier
			if earlier != nil && earlier.NeedsSync(known) {
				ids = append(ids, earlier.ID)
			}
		}
		remaining := int64(run.MaxLiveMessageBytes)
		for _, row := range slices.Backward(versions) {
			update.Versions = append(update.Versions, row.TurnVersion)
			if row.NeedsSync(known) {
				// Legacy subscriptions require one complete sync message. Bound
				// the bodies we fetch while allowing known turns to be reused.
				remaining -= row.Size
				if window == run.LiveFullHistory && remaining < 0 {
					return run.ErrTranscriptExportLimit
				}
				ids = append(ids, row.ID)
			}
		}
		if len(ids) != 0 {
			if err := transcriptQuery(turns()).Where("id IN ?", ids).Order("sequence ASC").Find(&changed).Error; err != nil {
				return err
			}
		}
		if len(changed) == 0 || changed[len(changed)-1].Run.ID != state.HeadID {
			var latest struct{ Payload []byte }
			if err := turns().Select("payload").Where("id = ?", state.HeadID).Take(&latest).Error; err != nil {
				return err
			}
			var stored run.Payload
			if len(latest.Payload) != 0 {
				if err := json.Unmarshal(latest.Payload, &stored); err != nil {
					return err
				}
			}
			options, err = json.Marshal(stored.Options)
			if err != nil {
				return err
			}
			update.LastOptions = new(run.Options)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if update == nil || len(update.Versions) == 0 {
		return update, nil
	}
	if len(changed) != 0 {
		update.ChangedTurns, err = decodeTranscriptRows(ctx, changed)
		if err != nil {
			return nil, err
		}
	}
	if update.LastOptions == nil {
		update.LastOptions = &update.ChangedTurns[len(update.ChangedTurns)-1].Payload.Options
	} else if len(options) != 0 {
		if err := json.Unmarshal(options, update.LastOptions); err != nil {
			return nil, err
		}
	}
	return update, nil
}

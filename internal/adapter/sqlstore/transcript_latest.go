package sqlstore

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/timing"
)

func (r *ConversationStore) TranscriptPage(ctx context.Context, ownerID, sessionID string, beforeSequence int) (*run.Transcript, error) {
	window := transcriptWindow{before: beforeSequence, paged: true}
	if beforeSequence != 0 {
		return r.transcript(ctx, ownerID, sessionID, window)
	}
	state, err := r.latestTranscriptState(ctx, ownerID, sessionID)
	if err != nil || state == nil {
		return nil, err
	}
	key := latestTranscriptKey{owner: ownerID, session: sessionID}
	if cached := r.latest.get(key); cached != nil && r.matchesLatestPage(state, cached) {
		defer timing.Start(ctx, "transcript_cache_hit")()
		page := &run.Transcript{TranscriptState: *state, Turns: cloneTranscriptTurns(cached.turns), NextBeforeSequence: cached.next}
		if cached.earlier != nil {
			page.EarlierTurn = new(cloneTranscriptTurn(*cached.earlier))
		}
		return page, nil
	}
	page, err := r.readLatestTranscript(ctx, state)
	if errors.Is(err, errTranscriptSnapshotChanged) {
		page, err = r.transcript(ctx, ownerID, sessionID, window)
	}
	if err == nil && page != nil && !page.Session.Active && len(page.Turns) > 0 {
		r.latest.put(key, page)
	}
	return page, err
}

func (r *ConversationStore) readLatestTranscript(ctx context.Context, state *run.TranscriptState) (*run.Transcript, error) {
	result := &run.Transcript{TranscriptState: *state}
	var turns []transcriptRow
	var earlier transcriptRow
	read := func(db *gorm.DB) error {
		if state.HeadID == "" {
			return checkEmptyTranscriptSnapshot(db, state)
		}
		var err error
		query := conversationTurns(db, state.Session.OwnerID, state.Session.ID)
		guard := transcriptSnapshotGuard(db, state)
		turns, result.NextBeforeSequence, err = readTranscriptPage(query.Session(&gorm.Session{}).Where("EXISTS (?)", guard))
		if err != nil {
			return err
		}
		if len(turns) == 0 || turns[0].Run.ID != state.HeadID {
			return errTranscriptSnapshotChanged
		}
		if needsEarlierTranscriptTurn(turns, result.NextBeforeSequence) {
			if !state.Session.Active {
				// The fallback takes a snapshot spanning both body reads.
				return errTranscriptSnapshotChanged
			}
			if err := readEarlierTranscriptTurn(query, result.NextBeforeSequence, &earlier); err != nil {
				return err
			}
		}
		result.RunningRevision = pageRunningRevision(state.Sync, turns, earlier.Run)
		return hydrateTranscriptSteering(db, turns, &earlier)
	}
	db := r.read.WithContext(ctx)
	var err error
	if state.Session.Active {
		err = transcriptReadTransaction(db, read)
	} else {
		err = read(db)
	}
	if err != nil {
		return nil, err
	}
	return decodeTranscriptPage(ctx, result, turns, earlier)
}

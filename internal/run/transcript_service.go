package run

import "context"

type transcriptStateKey struct{}

type transcriptPreflight struct {
	owner, session string
	state          *TranscriptState
}

// WithTranscriptState shares the metadata read by the response cache or sync validator.
func WithTranscriptState(ctx context.Context, owner, session string, state *TranscriptState) context.Context {
	return context.WithValue(ctx, transcriptStateKey{}, transcriptPreflight{owner, session, state})
}

func TranscriptStateFromContext(ctx context.Context, owner, session string) (*TranscriptState, bool) {
	read, ok := ctx.Value(transcriptStateKey{}).(transcriptPreflight)
	return read.state, ok && read.owner == owner && read.session == session
}

func (s *Service) runningTurnState(ctx context.Context, owner, sessionID string) (string, string, error) {
	if s.stores.RunControl != nil {
		return s.stores.RunControl.RunningTurnState(ctx, owner, sessionID)
	}
	id, revision := s.controls.runningTurn(sessionKey{owner, sessionID})
	return id, revision, nil
}

func (s *Service) TranscriptSyncState(ctx context.Context, owner, id string) (*TranscriptState, error) {
	return s.stores.Transcripts.TranscriptSyncState(ctx, owner, id)
}

func (s *Service) CheckTranscriptSync(ctx context.Context, owner, id string) (*TranscriptState, string, error) {
	s.sweepSteps(ctx)
	state, err := s.TranscriptSyncState(ctx, owner, id)
	if err != nil || state == nil || state.Sync == nil || !state.Session.Active {
		return state, "", err
	}
	if s.stores.RunControl != nil {
		return state, state.Sync.DatabaseRevision(), nil
	}
	_, revision := s.controls.runningTurn(sessionKey{owner, id})
	return state, revision, nil
}

func (s *Service) TranscriptUpdate(ctx context.Context, owner, id string, query TranscriptSyncQuery) (*TranscriptUpdate, error) {
	s.sweepSteps(ctx)
	updateQuery := TranscriptUpdateQuery{Known: query.Known, IncludeEarlierTurn: query.IncludeEarlierTurn}
	var activeID, activeRev string
	if s.stores.RunControl != nil {
		updateQuery.SkipRunningRevision = query.RunningRevision
	} else {
		activeID, activeRev = s.controls.runningTurn(sessionKey{owner, id})
		if activeRev != "" && activeRev == query.RunningRevision {
			updateQuery.SkipRunningID = activeID
		}
	}
	update, err := s.stores.Transcripts.TranscriptUpdate(ctx, owner, id, updateQuery)
	if err != nil || update == nil || s.stores.RunControl != nil {
		return update, err
	}
	update.RunningRevision = s.addTranscriptProgress(update.ChangedTurns)
	if update.RunningRevision == "" && activeID != "" {
		if update.HasRunningTurn(activeID) || (update.Sync != nil && update.Sync.RunningID == activeID) {
			update.RunningRevision = activeRev
		}
	}
	return update, nil
}

func (s *Service) TranscriptPage(ctx context.Context, owner, id string, beforeSequence int) (*Transcript, error) {
	s.sweepSteps(ctx)
	transcript, err := s.stores.Transcripts.TranscriptPage(ctx, owner, id, beforeSequence)
	if err != nil || transcript == nil {
		return transcript, err
	}
	if transcript.RunningRevision == "" || s.stores.RunControl == nil {
		transcript.RunningRevision = s.addTranscriptProgress(transcript.Turns)
		if turn := transcript.EarlierTurn; turn != nil && turn.Status == Running {
			transcript.RunningRevision = s.turnProgress(turn)
		}
	}
	if transcript.RunningRevision == "" && transcript.Session.Active && (transcript.Sync == nil || s.stores.RunControl == nil) {
		_, transcript.RunningRevision, err = s.runningTurnState(ctx, owner, id)
	}
	return transcript, err
}

func (s *Service) StreamTranscript(ctx context.Context, owner, id string, write func(TranscriptStream) error) error {
	turnID, revision, err := s.runningTurnState(ctx, owner, id)
	if err != nil {
		return err
	}
	progress := LiveProgress{}
	if s.stores.RunControl == nil {
		progress = s.controls.progress(sessionKey{owner, id}, turnID)
	}
	return s.stores.Transcripts.StreamTranscript(ctx, owner, id, func(stream TranscriptStream) error {
		if stream.Session != nil && stream.Session.Active && stream.RunningRevision == "" {
			stream.RunningRevision = revision
		}
		if stream.Next != nil && progress.TurnID != "" {
			next := stream.Next
			stream.Next = func() ([]Run, error) {
				batch, err := next()
				for i := range batch {
					turn := &batch[i]
					if turn.Status == Running && turn.ID == progress.TurnID {
						turn.Parts, turn.Steering, turn.LiveContext = progress.Parts, progress.Steering, progress.Context
					}
				}
				return batch, err
			}
		}
		return write(stream)
	})
}

func (s *Service) turnProgress(turn *Run) string {
	if s.stores.RunControl != nil {
		return turn.DatabaseRevision()
	}
	return s.controls.addProgress(turn)
}

func (s *Service) addTranscriptProgress(turns []Run) string {
	for i := range turns {
		if turn := &turns[i]; turn.Status == Running {
			return s.turnProgress(turn)
		}
	}
	return ""
}

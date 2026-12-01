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

func (s *Service) TranscriptSyncState(ctx context.Context, owner, id string) (*TranscriptState, error) {
	return s.stores.Transcripts.TranscriptSyncState(ctx, owner, id)
}

func (s *Service) CheckTranscriptSync(ctx context.Context, owner, id string) (*TranscriptState, string, error) {
	s.sweepSteps(ctx)
	state, err := s.TranscriptSyncState(ctx, owner, id)
	if err != nil || state == nil || state.Sync == nil || !state.Session.Active {
		return state, "", err
	}
	return state, state.Sync.DatabaseRevision(), nil
}

func (s *Service) TranscriptUpdate(ctx context.Context, owner, id string, query TranscriptSyncQuery) (*TranscriptUpdate, error) {
	s.sweepSteps(ctx)
	return s.stores.Transcripts.TranscriptUpdate(ctx, owner, id, TranscriptUpdateQuery{
		Known: query.Known, IncludeEarlierTurn: query.IncludeEarlierTurn, SkipRunningRevision: query.RunningRevision,
	})
}

func (s *Service) TranscriptPage(ctx context.Context, owner, id string, beforeSequence int) (*Transcript, error) {
	s.sweepSteps(ctx)
	transcript, err := s.stores.Transcripts.TranscriptPage(ctx, owner, id, beforeSequence)
	if err != nil || transcript == nil {
		return transcript, err
	}
	if transcript.RunningRevision == "" {
		for _, turn := range transcript.Turns {
			if turn.Status == Running {
				transcript.RunningRevision = turn.DatabaseRevision()
				break
			}
		}
		if turn := transcript.EarlierTurn; turn != nil && turn.Status == Running {
			transcript.RunningRevision = turn.DatabaseRevision()
		}
	}
	if transcript.RunningRevision == "" && transcript.Session.Active && transcript.Sync == nil {
		_, transcript.RunningRevision, err = s.stores.RunControl.RunningTurnState(ctx, owner, id)
	}
	return transcript, err
}

func (s *Service) StreamTranscript(ctx context.Context, owner, id string, write func(TranscriptStream) error) error {
	_, revision, err := s.stores.RunControl.RunningTurnState(ctx, owner, id)
	if err != nil {
		return err
	}
	return s.stores.Transcripts.StreamTranscript(ctx, owner, id, func(stream TranscriptStream) error {
		if stream.Session != nil && stream.Session.Active && stream.RunningRevision == "" {
			stream.RunningRevision = revision
		}
		return write(stream)
	})
}

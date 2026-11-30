package run

import "context"

func (s *Service) runningTurnState(ctx context.Context, owner, sessionID string) (string, string, error) {
	if s.stores.RunControl != nil {
		return s.stores.RunControl.RunningTurnState(ctx, owner, sessionID)
	}
	id, revision := s.controls.runningTurn(sessionKey{owner, sessionID})
	return id, revision, nil
}

func (s *Service) TranscriptUpdate(ctx context.Context, owner, id string, query TranscriptSyncQuery) (*TranscriptUpdate, error) {
	s.sweepSteps(ctx)
	activeID, activeRev, err := s.runningTurnState(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	updateQuery := TranscriptUpdateQuery{Known: query.Known, IncludeEarlierTurn: query.IncludeEarlierTurn}
	if activeRev != "" && query.RunningRevision == activeRev {
		updateQuery.SkipRunningID = activeID
		if s.stores.RunControl != nil {
			updateQuery.SkipRunningRevision = activeRev
		}
	}
	update, err := s.stores.Transcripts.TranscriptUpdate(ctx, owner, id, updateQuery)
	if err != nil || update == nil {
		return update, err
	}
	if rev := s.addTranscriptProgress(update.ChangedTurns); rev != "" {
		update.RunningRevision = rev
	} else if activeRev != "" && update.HasRunningTurn(activeID) {
		update.RunningRevision = activeRev
	}
	return update, nil
}

func (s *Service) TranscriptPage(ctx context.Context, owner, id string, beforeSequence int) (*Transcript, error) {
	s.sweepSteps(ctx)
	_, revision, err := s.runningTurnState(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	transcript, err := s.stores.Transcripts.TranscriptPage(ctx, owner, id, beforeSequence)
	if err != nil || transcript == nil {
		return transcript, err
	}
	transcript.RunningRevision = s.addTranscriptProgress(transcript.Turns)
	if turn := transcript.EarlierTurn; turn != nil && turn.Status == Running {
		transcript.RunningRevision = s.turnProgress(turn)
	}
	if transcript.RunningRevision == "" && transcript.Session.Active {
		transcript.RunningRevision = revision
	}
	return transcript, nil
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

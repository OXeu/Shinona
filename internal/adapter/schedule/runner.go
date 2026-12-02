package schedule

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

const (
	triggerManual    = "manual"
	triggerScheduled = "scheduled"
	statusQueued     = "queued"
	statusSkipped    = "skipped"
	statusSucceeded  = "succeeded"
	statusFailed     = "failed"
	statusSilenced   = "silenced"
	writeTimeout     = 5 * time.Second
)

type activeRun struct {
	mu   sync.Mutex
	item pinagent.ScheduleRun
}

// RunNow submits a manual turn without consuming an automatic occurrence.
// The operator can trigger it while the schedule is paused or has ended.
func (s *Service) RunNow(ctx context.Context, owner, pinAgentID, scheduleID string) (pinagent.ScheduleRun, error) {
	if !s.admitRun() {
		return pinagent.ScheduleRun{}, context.Canceled
	}
	defer s.watchers.Done()
	item, err := s.getScoped(ctx, owner, pinAgentID, scheduleID)
	if err != nil {
		return pinagent.ScheduleRun{}, err
	}
	agent, err := s.enabledAgent(ctx, owner, pinAgentID)
	if err != nil {
		return pinagent.ScheduleRun{}, err
	}
	return s.dispatch(ctx, s.lifetime(), item, agent, triggerManual, nil)
}

func (s *Service) dispatch(ctx, lifetime context.Context, item pinagent.Schedule, agent pinagent.Agent,
	trigger string, agentErr error,
) (pinagent.ScheduleRun, error) {
	record := pinagent.ScheduleRun{
		ID: uuid.New().String(), OwnerID: item.OwnerID, PinAgentID: item.PinAgentID, ScheduleID: item.ID,
		Trigger: trigger, Status: statusQueued,
	}
	if item.SessionMode == "main" {
		record.SessionID = agent.SessionID
	}
	record, err := s.createRunRecord(ctx, record)
	if err != nil {
		return pinagent.ScheduleRun{}, err
	}
	current := &activeRun{item: record}
	switch {
	case errors.Is(agentErr, pinagent.ErrDisabled):
		return s.finish(ctx, item, current, nil, statusSkipped, "The schedule plugin is disabled", "")
	case agentErr != nil:
		return s.failDispatch(ctx, item, current, agentErr)
	case trigger == triggerScheduled && item.SessionMode == "main" && item.OverlapPolicy == "skip" && agent.Active:
		return s.finish(ctx, item, current, nil, statusSkipped, "The main session already has an active turn", "")
	}

	if item.SessionMode == "isolated" {
		session, err := s.Runner.CreateSession(ctx, record.OwnerID, agent.ProjectID)
		if err != nil {
			return s.failDispatch(ctx, item, current, err)
		}
		current.item.SessionID = session.ID
	}

	// Register before submitting, since the turn may call the silence tool as soon as it starts.
	sessionID := current.item.SessionID
	s.active.Store(record.ID, current)
	turn, err := s.Runner.SubmitSystem(ctx, record.OwnerID, sessionID, item.Prompt, run.SystemMessage{
		Kind: "schedule", Source: "schedule", Title: item.Name,
		ScheduleID: item.ID, ScheduleName: item.Name, ScheduleRunID: record.ID,
	}, agent.RunOptions())
	if err != nil {
		defer s.active.Delete(record.ID)
		return s.failDispatch(ctx, item, current, err)
	}

	record, err = s.linkTurn(ctx, current, turn)
	if err != nil {
		s.logger().ErrorContext(ctx, "link schedule run to turn", "schedule_run_id", record.ID, "error", err)
	}
	s.watchers.Go(func() {
		defer s.active.Delete(record.ID)
		s.watchRun(lifetime, item, current, record, turn)
	})
	return record, nil
}

func (s *Service) createRunRecord(ctx context.Context, record pinagent.ScheduleRun) (pinagent.ScheduleRun, error) {
	// A claimed occurrence still needs a history entry when shutdown interrupts dispatch.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	return s.Runs.CreateScheduleRun(writeCtx, record)
}

func (s *Service) linkTurn(ctx context.Context, current *activeRun, turn run.Run) (pinagent.ScheduleRun, error) {
	current.mu.Lock()
	defer current.mu.Unlock()
	current.item.RunID, current.item.StartedAt = turn.ID, turn.StartedAt
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	err := s.saveRun(writeCtx, current, current.item)
	return current.item, err
}

func (s *Service) saveRun(ctx context.Context, current *activeRun, record pinagent.ScheduleRun) error {
	saved, err := s.Runs.UpdateScheduleRun(ctx, record)
	if err == nil {
		current.item = saved
	}
	return err
}

func (s *Service) failDispatch(ctx context.Context, item pinagent.Schedule, current *activeRun, cause error) (pinagent.ScheduleRun, error) {
	record, err := s.finish(ctx, item, current, nil, statusFailed, "", cause.Error())
	return record, errors.Join(cause, err)
}

func (s *Service) watchRun(ctx context.Context, item pinagent.Schedule, current *activeRun, record pinagent.ScheduleRun, turn run.Run) {
	var err error
	if !turn.Status.Completed() {
		turn, err = s.Runner.WaitRun(ctx, record.OwnerID, record.SessionID, record.RunID)
	}
	status, summary, detail := turnOutcome(turn, err)
	if _, err := s.finish(ctx, item, current, turn.StartedAt, status, summary, detail); err != nil &&
		!errors.Is(err, pinagent.ErrNotFound) {
		s.logger().ErrorContext(ctx, "finish schedule run", "schedule_run_id", record.ID, "error", err)
	}
}

func turnOutcome(turn run.Run, err error) (status, summary, detail string) {
	switch {
	case err != nil:
		return statusFailed, "", err.Error()
	case turn.Status == run.Succeeded:
		return statusSucceeded, turn.Output, ""
	case turn.Status == run.Stopped:
		return statusFailed, "", "The scheduled turn was stopped"
	default:
		return statusFailed, "", cmp.Or(turn.Output, "The scheduled turn failed")
	}
}

func (s *Service) finish(ctx context.Context, item pinagent.Schedule, current *activeRun, started *time.Time,
	status, summary, detail string,
) (pinagent.ScheduleRun, error) {
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	record, err := s.finishRecord(writeCtx, current, started, status, summary, detail)
	if err != nil {
		return record, err
	}
	if s.Notifier != nil {
		outcome := ScheduleOutcome{
			OwnerID: record.OwnerID, PinAgentID: record.PinAgentID, ScheduleID: record.ScheduleID,
			ScheduleName: item.Name, ScheduleRunID: record.ID, SessionID: record.SessionID, Status: record.Status,
			NotifyMode: item.NotifyMode, NotifyChannels: slices.Clone(item.NotifyChannels),
			Summary: record.Summary, ErrorText: record.ErrorText,
			Artifacts: s.outcomeArtifacts(writeCtx, record),
		}
		if err := s.Notifier.NotifyScheduleOutcome(writeCtx, outcome); err != nil {
			s.logger().ErrorContext(ctx, "notify schedule outcome", "schedule_run_id", record.ID, "error", err)
		}
	}
	return record, nil
}

func (s *Service) outcomeArtifacts(ctx context.Context, record pinagent.ScheduleRun) []ArtifactSummary {
	if record.RunID == "" {
		return nil
	}
	lookup := s.Artifacts
	if lookup == nil {
		lookup, _ = s.Runner.(ArtifactLookup)
	}
	if lookup == nil {
		return nil
	}
	items, err := lookup.ListTurnArtifacts(ctx, record.OwnerID, record.RunID)
	if err != nil {
		s.logger().WarnContext(ctx, "list scheduled turn artifacts", "schedule_run_id", record.ID, "error", err)
		return nil
	}
	var summaries []ArtifactSummary
	for _, item := range items {
		summaries = append(summaries, ArtifactSummary{
			ID: item.ID, Name: item.Name, MediaType: item.MediaType, SizeBytes: item.SizeBytes, Persisted: item.Persisted,
		})
	}
	return summaries
}

func (s *Service) finishRecord(ctx context.Context, current *activeRun, started *time.Time, status, summary, detail string,
) (pinagent.ScheduleRun, error) {
	current.mu.Lock()
	defer current.mu.Unlock()
	record := current.item
	if record.Status != statusSilenced {
		record.Status, record.Summary, record.ErrorText = status, summary, detail
	}
	if started != nil {
		record.StartedAt = started
	}
	record.FinishedAt = new(s.now())
	err := s.saveRun(ctx, current, record)
	return current.item, err
}

// MarkRunSilenced records the agent's decision to suppress delivery for an active run.
func (s *Service) MarkRunSilenced(ctx context.Context, owner, scheduleRunID, reason string) error {
	value, ok := s.active.Load(scheduleRunID)
	if !ok {
		return pinagent.ErrNotFound
	}
	current := value.(*activeRun)
	current.mu.Lock()
	defer current.mu.Unlock()
	record := current.item
	if record.OwnerID != owner || record.FinishedAt != nil {
		return pinagent.ErrNotFound
	}
	if record.Status == statusSilenced {
		return nil
	}
	record.Status, record.Summary = statusSilenced, strings.TrimSpace(reason)
	return s.saveRun(ctx, current, record)
}

func (s *Service) lifetime() context.Context {
	if s.Lifetime == nil {
		return context.Background()
	}
	return s.Lifetime
}

func (s *Service) admitRun() bool {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	if s.closed || s.lifetime().Err() != nil {
		return false
	}
	s.watchers.Add(1)
	return true
}

// Wait closes admission and waits for submissions and completion watchers.
func (s *Service) Wait() {
	s.watchMu.Lock()
	s.closed = true
	s.watchMu.Unlock()
	s.watchers.Wait()
}

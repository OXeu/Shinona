// Package schedule manages recurring and one-shot Pin Agent turns.
package schedule

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
	"uuid"

	"github.com/OXeu/shinona/internal/keylock"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

type AgentLookup interface {
	GetPinAgent(ctx context.Context, owner, pinAgentID string) (pinagent.Agent, error)
}

type TurnRunner interface {
	CreateSession(ctx context.Context, owner, projectID string) (run.Session, error)
	SubmitSystem(ctx context.Context, owner, sessionID, text string, system run.SystemMessage, options run.Options) (run.Run, error)
	WaitRun(ctx context.Context, owner, sessionID, runID string) (run.Run, error)
}

var _ TurnRunner = (*run.Service)(nil)

type ArtifactLookup interface {
	ListTurnArtifacts(ctx context.Context, ownerID, turnID string) ([]run.Artifact, error)
}

type ArtifactSummary = run.ArtifactSummary

type ScheduleOutcome struct {
	OwnerID        string
	PinAgentID     string
	ScheduleID     string
	ScheduleName   string
	ScheduleRunID  string
	SessionID      string
	Status         string
	NotifyMode     string
	NotifyChannels []string
	Summary        string
	ErrorText      string
	Artifacts      []ArtifactSummary
}

type OutcomeNotifier interface {
	NotifyScheduleOutcome(ctx context.Context, outcome ScheduleOutcome) error
}

type Service struct {
	Agents        AgentLookup
	Schedules     pinagent.ScheduleStore
	Runs          pinagent.ScheduleRunStore
	Runner        TurnRunner
	Artifacts     ArtifactLookup
	Notifier      OutcomeNotifier
	SweepInterval time.Duration
	Now           func() time.Time
	Logger        *slog.Logger
	// Lifetime governs asynchronous tracking. Cancel it before shutdown to interrupt outstanding waits.
	Lifetime context.Context

	mutations keylock.Locks[string]
	active    sync.Map // Schedule run ID to *activeRun.
	watchMu   sync.Mutex
	closed    bool
	watchers  sync.WaitGroup
}

func (s *Service) List(ctx context.Context, owner, pinAgentID string) ([]pinagent.Schedule, error) {
	items, err := s.Schedules.ListSchedules(ctx, owner, pinAgentID)
	if err != nil {
		return nil, err
	}
	for i := range items {
		if err := s.loadOutcome(ctx, &items[i]); err != nil {
			return nil, err
		}
	}
	return items, nil
}

func (s *Service) Get(ctx context.Context, owner, pinAgentID, scheduleID string) (pinagent.Schedule, error) {
	item, err := s.getScoped(ctx, owner, pinAgentID, scheduleID)
	if err == nil {
		err = s.loadOutcome(ctx, &item)
	}
	return item, err
}

func (s *Service) getScoped(ctx context.Context, owner, pinAgentID, scheduleID string) (pinagent.Schedule, error) {
	item, err := s.Schedules.GetSchedule(ctx, owner, scheduleID)
	if err != nil {
		return pinagent.Schedule{}, err
	}
	if item.PinAgentID != pinAgentID {
		return pinagent.Schedule{}, pinagent.ErrNotFound
	}
	return item, nil
}

func (s *Service) Create(ctx context.Context, owner, pinAgentID string, input CreateInput) (pinagent.Schedule, error) {
	if _, err := s.Agents.GetPinAgent(ctx, owner, pinAgentID); err != nil {
		return pinagent.Schedule{}, err
	}
	return s.create(ctx, owner, pinAgentID, input.updateInput())
}

func (s *Service) create(ctx context.Context, owner, pinAgentID string, input UpdateInput) (pinagent.Schedule, error) {
	item := pinagent.Schedule{
		ID: uuid.New().String(), OwnerID: owner, PinAgentID: pinAgentID, Enabled: true,
		Timezone: "UTC", SessionMode: "main", OverlapPolicy: "skip", NotifyMode: "agent",
	}
	if err := configure(&item, input, s.now()); err != nil {
		return pinagent.Schedule{}, err
	}
	return s.Schedules.CreateSchedule(ctx, item)
}

func (s *Service) Update(ctx context.Context, owner, pinAgentID, scheduleID string, input UpdateInput) (pinagent.Schedule, error) {
	return s.edit(ctx, owner, pinAgentID, scheduleID, func(item *pinagent.Schedule) error {
		return configure(item, input, s.now())
	})
}

func (s *Service) SetEnabled(ctx context.Context, owner, pinAgentID, scheduleID string, enabled bool) (pinagent.Schedule, error) {
	return s.edit(ctx, owner, pinAgentID, scheduleID, func(item *pinagent.Schedule) error {
		item.Enabled = enabled
		if !enabled {
			item.NextRunAt = nil
			return nil
		}
		now := s.now()
		if recurrenceEnded(*item, now) {
			return invalid("schedule has ended; update its timing or limits before resuming")
		}
		return refreshNext(item, now)
	})
}

func (s *Service) edit(ctx context.Context, owner, pinAgentID, scheduleID string,
	apply func(*pinagent.Schedule) error,
) (pinagent.Schedule, error) {
	release, err := s.mutations.Acquire(ctx, scheduleID, false)
	if err != nil {
		return pinagent.Schedule{}, err
	}
	defer release()
	item, err := s.getScoped(ctx, owner, pinAgentID, scheduleID)
	if err != nil {
		return pinagent.Schedule{}, err
	}
	if err := apply(&item); err != nil {
		return pinagent.Schedule{}, err
	}
	item, err = s.Schedules.UpdateSchedule(ctx, item)
	if err == nil {
		err = s.loadOutcome(ctx, &item)
	}
	return item, err
}

func (s *Service) Delete(ctx context.Context, owner, pinAgentID, scheduleID string) error {
	release, err := s.mutations.Acquire(ctx, scheduleID, false)
	if err != nil {
		return err
	}
	defer release()
	if _, err := s.getScoped(ctx, owner, pinAgentID, scheduleID); err != nil {
		return err
	}
	return s.Schedules.DeleteSchedule(ctx, owner, scheduleID)
}

func (s *Service) ListRuns(ctx context.Context, owner, pinAgentID, scheduleID string, limit int) ([]pinagent.ScheduleRun, error) {
	if _, err := s.getScoped(ctx, owner, pinAgentID, scheduleID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}
	return s.Runs.ListScheduleRuns(ctx, owner, scheduleID, min(limit, 100))
}

// Outcome fields come from durable history. Updating the schedule row here would
// rewrite the recurrence fields and could race a claim from another instance.
func (s *Service) loadOutcome(ctx context.Context, item *pinagent.Schedule) error {
	latest, err := s.Runs.ListScheduleRuns(ctx, item.OwnerID, item.ID, 1)
	if err != nil {
		return err
	}
	if len(latest) > 0 {
		item.LastStatus, item.LastError = latest[0].Status, latest[0].ErrorText
	}
	return nil
}

func (s *Service) enabledAgent(ctx context.Context, owner, id string) (pinagent.Agent, error) {
	agent, err := s.Agents.GetPinAgent(ctx, owner, id)
	if err != nil {
		return pinagent.Agent{}, err
	}
	if !agent.HasPlugin(run.PluginSchedule) {
		return pinagent.Agent{}, pinagent.ErrDisabled
	}
	return agent, nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

func invalid(message string) error {
	return fmt.Errorf("%w: %s", pinagent.ErrInvalid, message)
}

package a2a

import (
	"context"
	"errors"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

const taskSubmitFailure = "Could not submit the A2A turn"

type taskOutcome struct {
	state  string
	reply  string
	detail string
}

func (o taskOutcome) apply(task *pinagent.A2ATask) {
	task.State, task.ReplyText, task.ErrorText = o.state, o.reply, o.detail
}

func (s *Service) waitForTurn(ctx context.Context, agent pinagent.Agent, id string) taskOutcome {
	if err := ctx.Err(); err != nil {
		return runOutcome(run.Run{}, err)
	}
	item, err := s.Runner.WaitRun(ctx, agent.OwnerID, agent.SessionID, id)
	return runOutcome(item, err)
}

func runOutcome(item run.Run, err error) taskOutcome {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return taskOutcome{state: stateFailed, detail: "Timed out waiting for the A2A turn"}
	case errors.Is(err, context.Canceled):
		return taskOutcome{state: stateFailed, detail: "Waiting for the A2A turn was canceled"}
	case err != nil:
		return taskOutcome{state: stateFailed, detail: "Could not wait for the A2A turn"}
	case item.Status == run.Succeeded:
		return taskOutcome{state: stateCompleted, reply: item.Output}
	case item.Status == run.Stopped:
		return taskOutcome{state: stateCanceled, detail: "The A2A turn was canceled"}
	default:
		return taskOutcome{state: stateFailed, detail: "The A2A turn failed"}
	}
}

func (s *Service) submitTaskTurn(ctx context.Context, task *pinagent.A2ATask, target pinagent.Agent,
	md callMetadata, owner, text string,
) error {
	system := run.SystemMessage{
		Kind: "a2a", Caller: md.CallerName, CallerAgentID: md.CallerAgentID, TaskID: task.ID, PathHops: md.Path,
	}
	item, err := s.Runner.SubmitSystem(ctx, owner, target.SessionID, text, system, target.RunOptions())
	task.RunID = item.ID
	return err
}

func (s *Service) saveWorkingTask(ctx context.Context, task *pinagent.A2ATask, owner, sessionID string,
) (pinagent.A2ATask, error) {
	task.State = stateWorking
	updated, err := s.saveTask(ctx, *task)
	if err != nil {
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskWriteTimeout)
		defer cancel()
		stopErr := s.Runner.Stop(stopCtx, owner, sessionID, task.RunID)
		return pinagent.A2ATask{}, errors.Join(err, stopErr)
	}
	return updated, nil
}

func (s *Service) saveTask(ctx context.Context, task pinagent.A2ATask) (pinagent.A2ATask, error) {
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskWriteTimeout)
	defer cancel()
	return s.Tasks.UpdateA2ATask(writeCtx, task)
}

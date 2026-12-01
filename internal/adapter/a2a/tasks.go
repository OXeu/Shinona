package a2a

import (
	"context"
	"errors"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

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

func (s *Service) saveTask(ctx context.Context, task pinagent.A2ATask) (pinagent.A2ATask, error) {
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskWriteTimeout)
	defer cancel()
	return s.Tasks.UpdateA2ATask(writeCtx, task)
}

package a2a

import (
	"context"
	"errors"
	"fmt"

	"github.com/OXeu/shinona/internal/pinagent"
)

// Recover settles interrupted deliveries and resumes working tasks persisted before startup.
func (s *Service) Recover(ctx context.Context) error {
	tasks, err := s.Tasks.ListPendingA2ATasks(ctx)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		if err := s.recoverTask(ctx, task); err != nil && !errors.Is(err, pinagent.ErrNotFound) {
			return fmt.Errorf("recover task %s: %w", task.ID, err)
		}
	}
	return nil
}

func (s *Service) recoverTask(ctx context.Context, task pinagent.A2ATask) error {
	if task.State == stateSubmitted {
		return s.failRecoveredTask(ctx, task, "Service restarted before A2A delivery completed")
	}
	agent, err := s.Agents.GetPinAgent(ctx, task.OwnerID, task.PinAgentID)
	if errors.Is(err, pinagent.ErrNotFound) {
		return s.failRecoveredTask(ctx, task, "The Pin Agent no longer exists")
	}
	if err != nil {
		return err
	}
	switch task.Direction {
	case "inbound":
		if task.RunID == "" {
			_, err := s.settleInbound(ctx, agent, task.ID, taskOutcome{state: stateFailed, detail: "The A2A turn ID is missing"})
			return err
		}
		s.watchRecoveredTask(task, func(ctx context.Context) { s.finishAsyncInbound(ctx, agent, task) })
		return nil
	case "outbound":
		return s.recoverOutbound(ctx, agent, task)
	default:
		return s.failRecoveredTask(ctx, task, "Unknown A2A task direction")
	}
}

func (s *Service) failRecoveredTask(ctx context.Context, task pinagent.A2ATask, detail string) error {
	taskOutcome{state: stateFailed, detail: detail}.apply(&task)
	_, err := s.saveTask(ctx, task)
	return err
}

func (s *Service) recoverOutbound(ctx context.Context, caller pinagent.Agent, task pinagent.A2ATask) error {
	path := []string{caller.ID}
	await := func(ctx context.Context) taskOutcome { return s.recoverRemoteOutcome(ctx, task) }
	if task.TargetKind == "agent" {
		path = append(path, task.TargetID)
		target, err := s.Agents.GetPinAgent(ctx, task.OwnerID, task.TargetID)
		if err != nil && !errors.Is(err, pinagent.ErrNotFound) {
			return err
		}
		await = func(ctx context.Context) taskOutcome {
			switch {
			case errors.Is(err, pinagent.ErrNotFound):
				return taskOutcome{state: stateFailed, detail: "The target Pin Agent no longer exists"}
			case task.RunID == "":
				return taskOutcome{state: stateFailed, detail: "The A2A turn ID is missing"}
			default:
				return s.waitForTurn(ctx, target, task.RunID)
			}
		}
	}
	s.watchRecoveredTask(task, func(ctx context.Context) {
		s.finishAsyncOutbound(ctx, caller, task, path, await(ctx))
	})
	return nil
}

func (s *Service) recoverRemoteOutcome(ctx context.Context, task pinagent.A2ATask) taskOutcome {
	if err := ctx.Err(); err != nil {
		return remoteFailure(err)
	}
	if task.RemoteTaskID == "" {
		return taskOutcome{state: stateFailed, detail: "The remote A2A task ID is missing"}
	}
	req := SendRequest{TargetKind: task.TargetKind, TargetID: task.TargetID, CardURL: task.TargetID}
	target, _, err := s.externalTarget(ctx, task.OwnerID, req)
	if err != nil {
		return remoteFailure(err)
	}
	return s.pollRemote(ctx, task.OwnerID, target, task.RemoteTaskID, false)
}

func (s *Service) watchRecoveredTask(task pinagent.A2ATask, work func(context.Context)) {
	s.watchTask(task.ID, task.CreatedAt.Add(s.asyncTimeout()), func(ctx context.Context) {
		// A concurrent Recover may have listed this task before a previous watcher settled it.
		readCtx, cancel := context.WithTimeout(s.lifetime(), taskWriteTimeout)
		current, err := s.Tasks.GetA2ATask(readCtx, task.OwnerID, task.ID)
		cancel()
		if err != nil {
			if !errors.Is(err, pinagent.ErrNotFound) && s.lifetime().Err() == nil {
				s.logger().Error("Failed to reload A2A task for recovery", "taskID", task.ID, "error", err)
			}
			return
		}
		if current.State == stateWorking {
			work(ctx)
		}
	})
}

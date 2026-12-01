package a2a

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

func (s *Service) receive(ctx context.Context, agent pinagent.Agent, params sendParams) (pinagent.A2ATask, error) {
	text := partText(params.Message.Parts)
	if strings.TrimSpace(text) == "" {
		return pinagent.A2ATask{}, pinagent.ErrInvalid
	}
	metadata := inboundMetadata(params)
	if len(metadata.Path) >= s.maxHops() || slices.Contains(metadata.Path, agent.ID) {
		return pinagent.A2ATask{}, pinagent.ErrLoopDetected
	}
	task, err := s.startInbound(ctx, agent, text, metadata)
	if err != nil || taskTerminal(task.State) {
		return task, err
	}
	if !params.Configuration.nonblocking() {
		return s.finishInbound(ctx, agent, task)
	}
	if s.watchTask(task.ID, task.CreatedAt.Add(s.asyncTimeout()), func(ctx context.Context) {
		s.finishAsyncInbound(ctx, agent, task)
	}) {
		return task, nil
	}
	return s.settleInbound(ctx, agent, task.ID, taskOutcome{state: stateFailed, detail: "A2A service is shutting down"})
}

func inboundMetadata(params sendParams) callMetadata {
	var metadata callMetadata
	if params.Message.Metadata != nil {
		metadata = *params.Message.Metadata
	}
	if params.Metadata != nil {
		metadata.CallerName = cmp.Or(params.Metadata.CallerName, metadata.CallerName)
		metadata.CallerAgentID = cmp.Or(params.Metadata.CallerAgentID, metadata.CallerAgentID)
		if params.Metadata.Path != nil {
			metadata.Path = params.Metadata.Path
		}
	}
	metadata.CallerName = cmp.Or(strings.TrimSpace(metadata.CallerName), "External A2A agent")
	return metadata
}

func (s *Service) startInbound(ctx context.Context, agent pinagent.Agent, text string, md callMetadata) (pinagent.A2ATask, error) {
	task := pinagent.A2ATask{
		ID: uuid.NewString(), OwnerID: agent.OwnerID, PinAgentID: agent.ID, Direction: "inbound",
		TargetKind: "peer", TargetID: md.CallerAgentID, TargetName: md.CallerName, State: stateSubmitted, RequestText: text,
	}
	unlock, err := s.lockTask(ctx, task.ID)
	if err != nil {
		return pinagent.A2ATask{}, err
	}
	defer unlock()
	task, err = s.Tasks.CreateA2ATask(ctx, task)
	if err != nil {
		return pinagent.A2ATask{}, err
	}
	system := run.SystemMessage{
		Kind: "a2a", Caller: md.CallerName, CallerAgentID: md.CallerAgentID, TaskID: task.ID, PathHops: md.Path,
	}
	item, err := s.Runner.SubmitSystem(ctx, agent.OwnerID, agent.SessionID, text, system, agent.RunOptions())
	task.RunID = item.ID
	if err != nil {
		task.State, task.ErrorText = stateFailed, "Could not submit the A2A turn"
	} else {
		task.State = stateWorking
	}
	updated, writeErr := s.saveTask(ctx, task)
	if writeErr != nil && err == nil {
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskWriteTimeout)
		defer cancel()
		stopErr := s.Runner.Stop(stopCtx, agent.OwnerID, agent.SessionID, item.ID)
		return pinagent.A2ATask{}, errors.Join(writeErr, stopErr)
	}
	return updated, writeErr
}

func (s *Service) finishInbound(ctx context.Context, agent pinagent.Agent, task pinagent.A2ATask) (pinagent.A2ATask, error) {
	outcome := s.waitForTurn(ctx, agent, task.RunID)
	if err := s.lifetime().Err(); err != nil {
		return task, err
	}
	return s.settleInbound(ctx, agent, task.ID, outcome)
}

func (s *Service) finishAsyncInbound(ctx context.Context, agent pinagent.Agent, task pinagent.A2ATask) {
	if _, err := s.finishInbound(ctx, agent, task); err != nil && s.lifetime().Err() == nil {
		s.logger().Error("Failed to settle inbound A2A task", "taskID", task.ID, "error", err)
	}
}

func (s *Service) settleInbound(
	ctx context.Context, agent pinagent.Agent, id string, outcome taskOutcome,
) (pinagent.A2ATask, error) {
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskWriteTimeout)
	defer cancel()
	unlock, err := s.lockTask(writeCtx, id)
	if err != nil {
		return pinagent.A2ATask{}, err
	}
	defer unlock()
	task, err := s.inboundTask(writeCtx, agent, id)
	if err != nil || taskTerminal(task.State) {
		return task, err
	}
	outcome.apply(&task)
	return s.Tasks.UpdateA2ATask(writeCtx, task)
}

func (s *Service) inboundTask(ctx context.Context, agent pinagent.Agent, id string) (pinagent.A2ATask, error) {
	task, err := s.Tasks.GetA2ATask(ctx, agent.OwnerID, id)
	if err == nil && (task.PinAgentID != agent.ID || task.Direction != "inbound") {
		return pinagent.A2ATask{}, pinagent.ErrNotFound
	}
	return task, err
}

func (s *Service) cancelTask(ctx context.Context, agent pinagent.Agent, id string) (pinagent.A2ATask, error) {
	unlock, err := s.lockTask(ctx, id)
	if err != nil {
		return pinagent.A2ATask{}, err
	}
	defer unlock()
	task, err := s.inboundTask(ctx, agent, id)
	if err != nil {
		return pinagent.A2ATask{}, err
	}
	if taskTerminal(task.State) || task.RunID == "" {
		return pinagent.A2ATask{}, run.ErrNotRunning
	}
	if err := s.Runner.Stop(ctx, agent.OwnerID, agent.SessionID, task.RunID); err != nil {
		return pinagent.A2ATask{}, err
	}
	task.State, task.ReplyText, task.ErrorText = stateCanceled, "", ""
	return s.saveTask(ctx, task)
}

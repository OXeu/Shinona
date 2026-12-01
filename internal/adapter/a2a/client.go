package a2a

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

type SendRequest struct {
	TargetKind string `json:"targetKind"`
	TargetID   string `json:"targetId,omitempty"`
	CardURL    string `json:"cardUrl,omitempty"`
	Text       string `json:"text"`
	Wait       bool   `json:"wait"`
}

type SendReceipt struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Reply  string `json:"reply,omitempty"`
	Error  string `json:"error,omitempty"`
	TaskID string `json:"taskId,omitempty"`
}

func (s *Service) Send(ctx context.Context, owner, pinAgentID string, req SendRequest) (SendReceipt, error) {
	if strings.TrimSpace(req.Text) == "" {
		return SendReceipt{}, fmt.Errorf("%w: message text is required", pinagent.ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	stop := context.AfterFunc(s.lifetime(), cancel)
	defer stop()
	caller, err := s.Agents.GetPinAgent(ctx, owner, pinAgentID)
	if err != nil {
		return SendReceipt{}, err
	}
	if !caller.HasPlugin(run.PluginA2A) {
		return SendReceipt{}, pinagent.ErrDisabled
	}
	path, err := s.Runner.ActiveTurnPathHops(ctx, caller.OwnerID, caller.SessionID)
	if err != nil {
		return SendReceipt{}, err
	}
	path = append(slices.Clone(path), caller.ID)
	if len(path) > s.maxHops() || (req.TargetKind == "agent" && slices.Contains(path, req.TargetID)) {
		return SendReceipt{}, pinagent.ErrLoopDetected
	}
	task := pinagent.A2ATask{
		ID: uuid.NewString(), OwnerID: caller.OwnerID, PinAgentID: caller.ID, Direction: "outbound",
		TargetKind: req.TargetKind, TargetID: req.TargetID, State: stateSubmitted, RequestText: req.Text,
	}
	md := callMetadata{CallerName: "Pin Agent " + caller.Name, CallerAgentID: caller.ID, Path: path}
	if req.TargetKind == "agent" {
		return s.sendLocal(ctx, caller, task, md, req.Wait)
	}
	return s.sendExternal(ctx, caller, task, md, req)
}

func (s *Service) sendLocal(
	ctx context.Context, caller pinagent.Agent, task pinagent.A2ATask, md callMetadata, wait bool,
) (SendReceipt, error) {
	if strings.TrimSpace(task.TargetID) == "" {
		return SendReceipt{}, fmt.Errorf("%w: target ID is required", pinagent.ErrInvalid)
	}
	target, err := s.Agents.GetPinAgent(ctx, task.OwnerID, task.TargetID)
	if err != nil {
		return SendReceipt{}, err
	}
	if !target.HasPlugin(run.PluginA2A) {
		return SendReceipt{}, pinagent.ErrDisabled
	}
	store, err := s.targetStore()
	if err != nil {
		return SendReceipt{}, err
	}
	enabledIDs, err := store.ListA2ATargetAgentIDs(ctx, task.OwnerID, caller.ID)
	if err != nil {
		return SendReceipt{}, err
	}
	if !slices.Contains(enabledIDs, target.ID) {
		return SendReceipt{}, pinagent.ErrDisabled
	}
	task.TargetName = target.Name
	task, err = s.Tasks.CreateA2ATask(ctx, task)
	if err != nil {
		return SendReceipt{}, err
	}
	system := run.SystemMessage{
		Kind: "a2a", Caller: md.CallerName, CallerAgentID: md.CallerAgentID, TaskID: task.ID, PathHops: md.Path,
	}
	item, err := s.Runner.SubmitSystem(ctx, task.OwnerID, target.SessionID, task.RequestText, system, target.RunOptions())
	task.RunID = item.ID
	if err != nil {
		return s.finishOutbound(ctx, task, taskOutcome{state: stateFailed, detail: "Could not submit the A2A turn"})
	}
	await := func(ctx context.Context) taskOutcome {
		return s.waitForTurn(ctx, target, task.RunID)
	}
	if wait {
		return s.finishOutbound(ctx, task, await(ctx))
	}
	task.State = stateWorking
	if _, err := s.saveTask(ctx, task); err != nil {
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskWriteTimeout)
		defer cancel()
		stopErr := s.Runner.Stop(stopCtx, task.OwnerID, target.SessionID, item.ID)
		return SendReceipt{}, errors.Join(err, stopErr)
	}
	callbackPath := append(slices.Clone(md.Path), target.ID)
	return s.awaitOutbound(ctx, caller, task, callbackPath, await)
}

func (s *Service) sendExternal(
	ctx context.Context, caller pinagent.Agent, task pinagent.A2ATask, md callMetadata, req SendRequest,
) (SendReceipt, error) {
	target, name, err := s.externalTarget(ctx, task.OwnerID, req)
	if err != nil {
		return SendReceipt{}, err
	}
	task.TargetName = name
	if req.TargetKind == "card_url" {
		task.TargetID = strings.TrimSpace(req.CardURL)
	}
	task, err = s.Tasks.CreateA2ATask(ctx, task)
	if err != nil {
		return SendReceipt{}, err
	}
	id, outcome, old := s.sendRemote(ctx, target, task.ID, task.RequestText, md, req.Wait)
	task.RemoteTaskID = id
	if outcome.state != "" {
		return s.finishOutbound(ctx, task, outcome)
	}
	await := func(ctx context.Context) taskOutcome {
		return s.pollRemote(ctx, target, id, old)
	}
	if req.Wait {
		return s.finishOutbound(ctx, task, await(ctx))
	}
	task.State = stateWorking
	if _, err := s.saveTask(ctx, task); err != nil {
		return SendReceipt{}, err
	}
	return s.awaitOutbound(ctx, caller, task, md.Path, await)
}

func (s *Service) externalTarget(ctx context.Context, owner string, req SendRequest) (remoteAgent, string, error) {
	switch req.TargetKind {
	case "peer":
		if strings.TrimSpace(req.TargetID) == "" {
			return remoteAgent{}, "", fmt.Errorf("%w: target ID is required", pinagent.ErrInvalid)
		}
		peer, err := s.Peers.GetA2APeer(ctx, owner, req.TargetID)
		if err != nil {
			return remoteAgent{}, "", err
		}
		if !peer.Enabled {
			return remoteAgent{}, "", pinagent.ErrDisabled
		}
		return remoteAgent{endpoint: peer.Endpoint, token: peer.AuthToken}, peer.Name, nil
	case "card_url":
		cardURL := strings.TrimSpace(req.CardURL)
		card, endpoint, err := s.FetchAgentCard(ctx, cardURL, "")
		if err != nil {
			return remoteAgent{}, "", err
		}
		return remoteAgent{endpoint: endpoint}, cardName(card, cardURL), nil
	default:
		return remoteAgent{}, "", fmt.Errorf("%w: unknown A2A target kind", pinagent.ErrInvalid)
	}
}

func (s *Service) awaitOutbound(
	ctx context.Context, caller pinagent.Agent, task pinagent.A2ATask, path []string, await func(context.Context) taskOutcome,
) (SendReceipt, error) {
	if s.watchTask(task.ID, task.CreatedAt.Add(s.asyncTimeout()), func(ctx context.Context) {
		s.finishAsyncOutbound(ctx, caller, task, path, await(ctx))
	}) {
		return SendReceipt{ID: task.ID, State: "sent", TaskID: receiptTaskID(task)}, nil
	}
	return s.finishOutbound(ctx, task, taskOutcome{state: stateFailed, detail: "A2A service is shutting down"})
}

func (s *Service) finishAsyncOutbound(
	ctx context.Context, caller pinagent.Agent, task pinagent.A2ATask, path []string, outcome taskOutcome,
) {
	if s.lifetime().Err() != nil {
		return
	}
	receipt, err := s.finishOutbound(ctx, task, outcome)
	if err != nil {
		s.logger().Error("Failed to settle outbound A2A task", "taskID", task.ID, "error", err)
		return
	}
	s.deliverCallback(caller, task, path, receipt)
}

func (s *Service) finishOutbound(ctx context.Context, task pinagent.A2ATask, outcome taskOutcome) (SendReceipt, error) {
	outcome.apply(&task)
	if _, err := s.saveTask(ctx, task); err != nil {
		return SendReceipt{}, err
	}
	state := "replied"
	if outcome.state != stateCompleted {
		state = "failed"
	}
	return SendReceipt{ID: task.ID, State: state, Reply: task.ReplyText, Error: task.ErrorText, TaskID: receiptTaskID(task)}, nil
}

func receiptTaskID(task pinagent.A2ATask) string {
	if task.TargetKind == "agent" {
		return task.ID
	}
	return task.RemoteTaskID
}

func (s *Service) deliverCallback(caller pinagent.Agent, task pinagent.A2ATask, path []string, receipt SendReceipt) {
	ctx, cancel := context.WithTimeout(s.lifetime(), s.timeout())
	defer cancel()
	agent, err := s.Agents.GetPinAgent(ctx, caller.OwnerID, caller.ID)
	if errors.Is(err, pinagent.ErrNotFound) || (err == nil && !agent.HasPlugin(run.PluginA2A)) {
		return
	}
	if err != nil {
		s.logger().Error("Failed to load A2A callback recipient", "taskID", task.ID, "error", err)
		return
	}
	system := run.SystemMessage{Kind: "a2a", Caller: task.TargetName, TaskID: task.ID, PathHops: path}
	if task.TargetKind == "agent" {
		system.CallerAgentID = task.TargetID
	}
	body := receipt.Reply
	if receipt.State == "failed" {
		system.Reason = receipt.Error
		body = receipt.Error
	} else if strings.TrimSpace(body) == "" {
		system.Title = "A2A reply"
	}
	if _, err := s.Runner.SubmitSystem(ctx, agent.OwnerID, agent.SessionID, body, system, agent.RunOptions()); err != nil {
		s.logger().Error("Failed to deliver A2A callback", "taskID", task.ID, "error", err)
	}
}

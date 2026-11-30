package pigo

import (
	"context"
	"fmt"
	"slices"

	"github.com/sky-valley/pi/agent"
	"github.com/sky-valley/pi/ai"

	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

var _ run.StepAgent = (*Agent)(nil)

func (a *Agent) RunStep(ctx context.Context, input run.Input, workspace sandbox.Workspace) (run.StepResult, error) {
	model, reasoning := a.selectedModel(input.Payload.Options)
	if len(input.Payload.Images) > 0 && !slices.Contains(model.Input, "image") {
		err := fmt.Errorf("%w: the selected model does not accept images", run.ErrModelResponse)
		return run.StepResult{Outcome: run.StepFailed, Result: run.Result{ContextWindow: model.ContextWindow}}, err
	}
	state, err := newPiStep(input, model.ContextWindow)
	if err != nil {
		return run.StepResult{Outcome: run.StepFailed, Checkpoint: input.Checkpoint}, err
	}
	loop, cancel := context.WithCancel(ctx)
	defer cancel()
	state.tools = &stepToolControl{runID: input.RunID, isYield: state.isYield, cancel: cancel}
	outcome, err := a.executePiStep(loop, state, workspace, model, reasoning)
	if state.tools.detached.Load() || state.isYield() {
		outcome = run.StepYielded
	} else if ctx.Err() != nil {
		outcome = run.StepStopped
	}
	return state.result(ctx, outcome, err)
}

func (a *Agent) executePiStep(ctx context.Context, s *piStep, workspace sandbox.Workspace,
	model ai.Model, reasoning agent.ThinkingLevel,
) (run.StepOutcome, error) {
	if err := ctx.Err(); err != nil {
		return run.StepStopped, err
	}
	assistant, pending := pendingToolCalls(s.messages)
	if len(pending) == 0 {
		if _, err := s.drainSteering(ctx); err != nil {
			return run.StepYielded, err
		}
		if s.lastAssistant() != nil {
			return run.StepDone, nil
		}
	}
	loadout, closeTools, err := a.openTools(ctx, s.input, workspace, s.tools)
	if err != nil {
		return run.StepFailed, err
	}
	defer closeTools()
	if len(pending) != 0 {
		err := s.resumeTools(ctx, loadout, assistant, pending)
		return run.StepContinue, err
	}
	before := len(s.messages)
	if err := a.runModelStep(ctx, s, model, reasoning, loadout); err != nil {
		return run.StepFailed, err
	}
	if len(s.messages) == before {
		return run.StepFailed, run.ErrModelResponse
	}
	if s.lastAssistant() == nil {
		// A complete batch leaves tool results for the next model request.
		return run.StepContinue, nil
	}
	steered, err := s.drainSteering(ctx)
	if err != nil {
		return run.StepYielded, err
	}
	if steered {
		return run.StepContinue, nil
	}
	return run.StepDone, nil
}

func (a *Agent) runModelStep(ctx context.Context, s *piStep, model ai.Model, reasoning agent.ThinkingLevel, loadout toolLoadout) error {
	session, prompt, err := a.newSession(s.input, model, reasoning, loadout)
	if err != nil {
		return err
	}
	history, err := s.modelHistory(model)
	if err != nil {
		return fmt.Errorf("load agent messages: %w", err)
	}
	history.load(session, prompt)
	engine := session.Agent
	engine.FinishTurn = func(context.Context, agent.AgentTurnContext) agent.AgentTurnDecision { return agent.TurnEnd }
	s.trackCompaction(engine, prompt.Timestamp, history)
	defer session.Subscribe(s.event)()
	err = engine.Continue(ctx)
	if s.saveErr != nil {
		return s.saveErr
	}
	if s.failure != nil {
		_, err = finalAnswer(run.Result{}, s.failure, err)
		return err
	}
	return err
}

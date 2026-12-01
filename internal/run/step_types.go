package run

import (
	"context"

	"github.com/OXeu/shinona/internal/sandbox"
)

type StepOutcome uint8

const (
	StepDone StepOutcome = iota
	StepContinue
	StepYielded
	StepStopped
	StepFailed
)

type StepResult struct {
	Outcome    StepOutcome
	StepIndex  int
	Checkpoint *StepCheckpoint
	Result     Result
}

type StepAgent interface {
	RunStep(ctx context.Context, input Input, workspace sandbox.Workspace) (StepResult, error)
}

type StepEvent struct {
	RunID string `json:"runId"`
}

type StepDispatcher interface {
	DispatchStep(ctx context.Context, event StepEvent) error
}

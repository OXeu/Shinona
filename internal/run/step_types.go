package run

import "context"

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

type StepEvent struct {
	RunID string `json:"runId"`
}

type StepDispatcher interface {
	DispatchStep(ctx context.Context, event StepEvent) error
}

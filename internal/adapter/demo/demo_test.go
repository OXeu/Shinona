package demo

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/OXeu/shinona/internal/run"
)

func TestRunStepCheckpointsSteering(t *testing.T) {
	previous := &run.StepCheckpoint{StepIndex: 2, Parts: []run.TurnPart{{Kind: "text", Text: "earlier"}}}
	input := run.Input{Prompt: "prompt", Checkpoint: previous, DrainSteering: func(context.Context) ([]string, error) {
		t.Fatal("demo must checkpoint steering before acknowledging it")
		return nil, nil
	}}
	var saved run.StepCheckpoint
	input.CheckpointSteering = func(_ context.Context, build func([]string) (run.StepCheckpoint, error)) error {
		// The transaction can retry with the same pending message.
		if _, err := build([]string{"steer"}); err != nil {
			return err
		}
		var err error
		saved, err = build([]string{"steer"})
		return err
	}
	result, err := (Agent{}).RunStep(t.Context(), input, nil)
	if err != nil || result.Outcome != run.StepDone || result.StepIndex != previous.StepIndex {
		t.Fatalf("run step: outcome = %v, index = %d, error = %v", result.Outcome, result.StepIndex, err)
	}
	if len(saved.Parts) != 2 || saved.Parts[0].Text != "earlier" || saved.Parts[1].Text != "steer" ||
		!strings.HasSuffix(result.Result.Output, "\n\nprompt\nearlier\nsteer") {
		t.Fatalf("checkpoint parts = %+v, output = %q", saved.Parts, result.Result.Output)
	}

	writeErr := errors.New("checkpoint write failed")
	input.CheckpointSteering = func(_ context.Context, build func([]string) (run.StepCheckpoint, error)) error {
		if _, err := build([]string{"steer"}); err != nil {
			return err
		}
		return writeErr
	}
	result, err = (Agent{}).RunStep(t.Context(), input, nil)
	if !errors.Is(err, writeErr) || result.Outcome != run.StepYielded || result.Checkpoint != previous {
		t.Fatalf("failed checkpoint: outcome = %v, checkpoint = %+v, error = %v", result.Outcome, result.Checkpoint, err)
	}
}

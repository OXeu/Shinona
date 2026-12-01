// Package demo lets contributors exercise the application without external services.
package demo

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

type Agent struct{}

func (Agent) RunStep(ctx context.Context, input run.Input, _ sandbox.Workspace) (run.StepResult, error) {
	if err := ctx.Err(); err != nil {
		return run.StepResult{Outcome: run.StepStopped}, err
	}
	var checkpoint run.StepCheckpoint
	if input.Checkpoint != nil {
		checkpoint = *input.Checkpoint
	}
	if input.CheckpointSteering != nil {
		next := checkpoint
		err := input.CheckpointSteering(ctx, func(texts []string) (run.StepCheckpoint, error) {
			next = checkpoint
			next.Parts = slices.Clip(checkpoint.Parts)
			for _, text := range texts {
				next.Parts = append(next.Parts, run.TurnPart{Kind: "text", Text: text})
			}
			return next, nil
		})
		if err != nil {
			return run.StepResult{Outcome: run.StepYielded, StepIndex: checkpoint.StepIndex, Checkpoint: input.Checkpoint}, err
		}
		checkpoint = next
	}
	parts := []string{input.Prompt}
	for _, part := range checkpoint.Parts {
		parts = append(parts, part.Text)
	}
	for _, image := range input.Payload.Images {
		parts = append(parts, image.Name)
	}
	result := run.Result{Output: fmt.Sprintf("Demo response · %d earlier turns in context\n\n%s",
		len(input.History), strings.Join(parts, "\n"))}
	return run.StepResult{Outcome: run.StepDone, StepIndex: checkpoint.StepIndex, Checkpoint: &checkpoint, Result: result}, nil
}

type Provider struct{}

func (Provider) Policies(string) []sandbox.Policy {
	return []sandbox.Policy{sandbox.Fresh, sandbox.Shared}
}

func (Provider) Acquire(_ context.Context, _ sandbox.Spec) (sandbox.Workspace, error) {
	return workspace{}, nil
}

var errDisabled = errors.New("sandbox operations are disabled in demo mode")

type workspace struct{}

func (workspace) ReadFile(context.Context, string) ([]byte, error) {
	return nil, errDisabled
}

func (workspace) WriteFile(context.Context, string, []byte) error {
	return errDisabled
}

func (workspace) Exec(context.Context, sandbox.Command) (sandbox.Result, error) {
	return sandbox.Result{}, errDisabled
}

func (workspace) Close(context.Context) error {
	return nil
}

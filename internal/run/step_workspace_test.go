package run

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

func TestStepRunnerStopsClaimedTurnIfItsProjectChanged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		item := claimedStep("turn")
		item.ProjectID = "removed"
		writes := make(chan Completion, 1)
		store := &stepStoreFixture{
			claim: func(string, string, time.Time) *Run { return item },
			done: func(_, _ string, completion Completion) error {
				writes <- completion
				return nil
			},
		}
		runner := stepRunnerFixture(store, nil)
		runner.Resolve = func(context.Context, string, string) (Target, error) {
			t.Error("claimed turn attempted to resolve the replacement workspace")
			return Target{}, ErrSandboxProvider
		}
		release, ok := runner.Controls.leases.TryAcquire(sandbox.ProjectKey{OwnerID: item.OwnerID, ProjectID: item.ProjectID}, false)
		if !ok {
			t.Fatal("could not acquire the removal gate")
		}
		defer release()
		done := make(chan error, 1)
		go func() { done <- runner.ExecuteStep(t.Context(), item.ID) }()
		synctest.Wait()
		if len(writes) != 0 {
			t.Fatal("claimed turn bypassed the original project's gate")
		}
		release()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if completion := <-writes; completion.Status != Stopped || !completion.Unstarted || len(completion.Parts) != 0 {
			t.Fatalf("moved turn completion: %+v", completion)
		}
	})
}

func TestStepRunnerBoundsWorkspaceStartup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var finished Completion
		store := &stepStoreFixture{
			claim: func(id, _ string, _ time.Time) *Run { return claimedStep(id) },
			done: func(_, _ string, completion Completion) error {
				finished = completion
				return nil
			},
		}
		runner := stepRunnerFixture(store, nil)
		runner.Workspace = DefaultWorkspaceTimeouts()
		runner.Workspace.Lifecycle = 4 * time.Second
		runner.Resolve = func(ctx context.Context, _, _ string) (Target, error) {
			if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(start.Add(runner.Workspace.Lifecycle)) {
				t.Errorf("provider resolution deadline = %v (%t)", deadline, ok)
			}
			provider := stepWorkspaceProvider(func(lease context.Context) (sandbox.Workspace, error) {
				<-lease.Done()
				return nil, lease.Err()
			})
			return Target{Provider: provider, ResolveAgent: func(context.Context, string) (Agent, error) {
				time.Sleep(time.Second)
				return stepAgentFixture(func(context.Context, Input, sandbox.Workspace) (StepResult, error) {
					t.Error("agent ran before the workspace was acquired")
					return StepResult{}, nil
				}), nil
			}}, nil
		}
		if err := runner.ExecuteStep(t.Context(), "turn"); err != nil {
			t.Fatal(err)
		}
		if time.Since(start) != runner.Workspace.Lifecycle || finished.Status != Failed ||
			len(finished.Parts) != 1 || finished.Parts[0].Text != "deadline" || len(runner.Controls.active) != 0 {
			t.Fatalf("startup ended after %v with %+v", time.Since(start), finished)
		}
	})
}

func TestStepRunnerKeepsAcquiredWorkspacePastStartupDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var lease context.Context
		var closed bool
		var finished Completion
		store := &stepStoreFixture{
			claim: func(id, _ string, _ time.Time) *Run { return claimedStep(id) },
			done: func(_, _ string, completion Completion) error {
				finished = completion
				return nil
			},
		}
		runner := stepRunnerFixture(store, nil)
		runner.Workspace = DefaultWorkspaceTimeouts()
		runner.Workspace.Lifecycle = time.Second
		provider := func(ctx context.Context) (sandbox.Workspace, error) {
			lease = ctx
			return timedWorkspace{close: func(context.Context) error {
				closed = true
				return nil
			}}, nil
		}
		agent := func(ctx context.Context, _ Input, _ sandbox.Workspace) (StepResult, error) {
			time.Sleep(3 * time.Minute)
			if _, bounded := ctx.Deadline(); bounded || lease.Err() != nil {
				t.Errorf("agent deadline = %t, workspace lease error = %v", bounded, lease.Err())
			}
			return StepResult{Outcome: StepDone, Result: Result{Output: "done"}}, ctx.Err()
		}
		runner.Resolve = stepTarget(provider, agent)
		if err := runner.ExecuteStep(t.Context(), "turn"); err != nil {
			t.Fatal(err)
		}
		if finished.Status != Succeeded || finished.Output != "done" || !closed || lease.Err() != context.Canceled {
			t.Fatalf("completed step = %+v, closed = %t, lease error = %v", finished, closed, lease.Err())
		}
	})
}

func TestStepRunnerPreservesOutcomeDuringWorkspaceCleanup(t *testing.T) {
	for _, tc := range []struct {
		name       string
		agentError error
		panicClose bool
		status     Status
		failure    string
	}{
		{name: "answered", status: Succeeded},
		{name: "model idle", agentError: ErrModelIdle, status: Failed, failure: "model_idle"},
		{name: "workspace cleanup panics", panicClose: true, status: Succeeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var finished Completion
				store := &stepStoreFixture{
					claim: func(id, _ string, _ time.Time) *Run { return claimedStep(id) },
					done: func(_, _ string, completion Completion) error {
						finished = completion
						return nil
					},
				}
				runner := stepRunnerFixture(store, nil)
				var cleanupError error
				workspace := timedWorkspace{close: func(cleanup context.Context) error {
					if runner.Controls.cancelActive(sessionKey{"owner", "session"}, "turn") {
						t.Error("local cancellation accepted during workspace cleanup")
					}
					if tc.panicClose {
						panic("cleanup panic")
					}
					<-cleanup.Done()
					cleanupError = cleanup.Err()
					return cleanupError
				}}
				runner.Resolve = stepTarget(
					func(context.Context) (sandbox.Workspace, error) { return workspace, nil },
					func(context.Context, Input, sandbox.Workspace) (StepResult, error) {
						return StepResult{Outcome: StepDone, Result: Result{Output: "model output"}}, tc.agentError
					},
				)
				if err := runner.ExecuteStep(t.Context(), "turn"); err != nil {
					t.Fatal(err)
				}
				if !tc.panicClose && !errors.Is(cleanupError, context.DeadlineExceeded) {
					t.Fatalf("workspace cleanup returned %v", cleanupError)
				}
				if finished.Status != tc.status || finished.Output != "model output" {
					t.Fatalf("workspace cleanup returned %v; persisted completion: %+v", cleanupError, finished)
				}
				var failure string
				for _, part := range finished.Parts {
					if part.Kind == "failure" {
						failure = part.Text
					}
				}
				if failure != tc.failure {
					t.Fatalf("persisted failure reason %q, want %q", failure, tc.failure)
				}
			})
		})
	}
}

func TestStepRunnerBoundsCleanupBeforeYieldingOnShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := DefaultWorkspaceTimeouts()
		limits.Cleanup = 2 * time.Second
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		var operations []string
		store := &stepStoreFixture{
			claim: func(id, _ string, _ time.Time) *Run { return claimedStep(id) },
			yield: func(_, _ string, _ int) error {
				operations = append(operations, "yield")
				return nil
			},
		}
		runner := stepRunnerFixture(store, nil)
		runner.Workspace = limits
		workspace := timedWorkspace{close: func(cleanup context.Context) error {
			deadline, ok := cleanup.Deadline()
			if !ok || cleanup.Err() != nil || !deadline.Equal(start.Add(limits.Cleanup)) {
				t.Errorf("workspace cleanup deadline = %v (%t), context error = %v", deadline, ok, cleanup.Err())
			}
			<-cleanup.Done()
			operations = append(operations, "close")
			return cleanup.Err()
		}}
		runner.Resolve = stepTarget(
			func(context.Context) (sandbox.Workspace, error) { return workspace, nil },
			func(stepCtx context.Context, _ Input, _ sandbox.Workspace) (StepResult, error) {
				cancel()
				<-stepCtx.Done()
				return StepResult{Outcome: StepYielded}, stepCtx.Err()
			},
		)
		if err := runner.ExecuteStep(ctx, "turn"); err != nil {
			t.Fatal(err)
		}
		if time.Since(start) != limits.Cleanup || !slices.Equal(operations, []string{"close", "yield"}) {
			t.Fatalf("shutdown performed %v after %v", operations, time.Since(start))
		}
	})
}

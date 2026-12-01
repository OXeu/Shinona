package run

import (
	"context"
	"log/slog"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

type stepStoreFixture struct {
	StepStore
	claim    func(string, string, time.Time) *Run
	renew    func(string, string, time.Time) bool
	yield    func(string, string, int) error
	done     func(string, string, Completion) error
	save     func(StepCheckpoint) error
	sweep    func() []Run
	eligible []Run
	next     *Run
}

func (s *stepStoreFixture) ClaimStep(_ context.Context, id, owner string, now time.Time, _ time.Duration) (*Run, error) {
	return s.claim(id, owner, now), nil
}

func (s *stepStoreFixture) RenewLease(_ context.Context, id, owner string, expires time.Time) (bool, error) {
	return s.renew == nil || s.renew(id, owner, expires), nil
}

func (s *stepStoreFixture) SaveStepCheckpoint(_ context.Context, _, _ string, checkpoint StepCheckpoint) error {
	return s.save(checkpoint)
}

func (s *stepStoreFixture) YieldStep(_ context.Context, id, owner string, index int) error {
	return s.yield(id, owner, index)
}

func (s *stepStoreFixture) CompleteStep(_ context.Context, id, owner string, completion Completion) error {
	return s.done(id, owner, completion)
}

func (s *stepStoreFixture) NextEligibleRun(context.Context, string, string) (*Run, error) {
	return s.next, nil
}

func (s *stepStoreFixture) SweepExpiredLeases(context.Context, time.Time, int) ([]Run, error) {
	return s.sweep(), nil
}

func (s *stepStoreFixture) ListEligibleRuns(context.Context, time.Time, int) ([]Run, error) {
	return s.eligible, nil
}

type recordStep func(context.Context, StepEvent) error

func (f recordStep) DispatchStep(ctx context.Context, event StepEvent) error { return f(ctx, event) }

type stepAgentFixture func(context.Context, Input, sandbox.Workspace) (StepResult, error)

func (f stepAgentFixture) RunStep(ctx context.Context, input Input, ws sandbox.Workspace) (StepResult, error) {
	return f(ctx, input, ws)
}

func stepRunnerFixture(store *stepStoreFixture, agent stepAgentFixture) StepRunner {
	return StepRunner{
		Stores: ServiceStores{
			Steps: store, Execution: stepExecutionFixture{}, Projects: workspaceTestRepository{}, RunControl: &stepRemoteControl{},
		},
		Resolve: stepTarget(stepWorkspaceProvider(func(context.Context) (sandbox.Workspace, error) {
			return &stubWorkspace{}, nil
		}), agent),
		Controls: &Controls{},
		Logger:   slog.New(slog.DiscardHandler),
	}
}

func stepTarget(provider stepWorkspaceProvider, agent stepAgentFixture) ResolveTarget {
	return func(context.Context, string, string) (Target, error) {
		return Target{Provider: provider, ResolveAgent: func(context.Context, string) (Agent, error) { return agent, nil }}, nil
	}
}

type stepExecutionFixture struct{ ExecutionRepository }

func (stepExecutionFixture) SessionProject(context.Context, string, string) (string, error) {
	return "", nil
}

func (stepExecutionFixture) History(context.Context, Run, int) ([]Exchange, error) {
	return nil, nil
}

type stepWorkspaceProvider func(context.Context) (sandbox.Workspace, error)

func (stepWorkspaceProvider) Policies(string) []sandbox.Policy {
	return []sandbox.Policy{sandbox.Shared}
}

func (p stepWorkspaceProvider) Acquire(ctx context.Context, _ sandbox.Spec) (sandbox.Workspace, error) {
	return p(ctx)
}

func claimedStep(id string) *Run {
	return &Run{ID: id, OwnerID: "owner", SessionID: "session", Policy: sandbox.Shared, Status: Running}
}

func TestStepRunnerRenewsLeaseAndDispatchesNextRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var holder string
		renewed := make(chan struct{}, 1)
		store := &stepStoreFixture{next: &Run{ID: "next"}}
		store.claim = func(id, owner string, now time.Time) *Run {
			holder = owner
			item := claimedStep(id)
			item.LeaseExpiresAt = new(now.Add(3 * time.Second))
			return item
		}
		store.renew = func(id, owner string, expires time.Time) bool {
			if id != "current" || owner != holder || !expires.After(time.Now().Add(2*time.Second)) {
				t.Errorf("renewal used %s, %s, %v", id, owner, expires)
			}
			renewed <- struct{}{}
			return true
		}
		store.done = func(id, owner string, finished Completion) error {
			if id != "current" || owner != holder || finished.Status != Succeeded || finished.Output != "done" {
				t.Errorf("unexpected completion %s, %+v", id, finished)
			}
			return nil
		}
		runner := stepRunnerFixture(store, func(ctx context.Context, input Input, _ sandbox.Workspace) (StepResult, error) {
			<-renewed
			if ctx.Err() != nil || input.RunID != "current" || input.IsYieldCancel() {
				t.Error("step did not retain its lease")
			}
			return StepResult{Outcome: StepDone, Result: Result{Output: "done"}}, nil
		})
		runner.LeaseTTL = 3 * time.Second
		var events []StepEvent
		runner.Dispatcher = recordStep(func(_ context.Context, event StepEvent) error {
			events = append(events, event)
			return nil
		})
		if err := runner.ExecuteStep(t.Context(), "current"); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(events, []StepEvent{{RunID: "next"}}) || len(runner.Controls.active) != 0 {
			t.Fatalf("completion dispatched %v and left %d active turns", events, len(runner.Controls.active))
		}
	})
}

type stepRemoteControl struct {
	RunControlRepository
	requested atomic.Bool
}

func (c *stepRemoteControl) StopRequested(context.Context, string) (bool, error) {
	return c.requested.Load(), nil
}

func TestStepRunnerCancelsOnRemoteStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		control := &stepRemoteControl{}
		var status Status
		store := &stepStoreFixture{
			claim: func(id, _ string, _ time.Time) *Run { return claimedStep(id) },
			done: func(_, _ string, completion Completion) error {
				status = completion.Status
				return nil
			},
		}
		runner := stepRunnerFixture(store, func(ctx context.Context, input Input, _ sandbox.Workspace) (StepResult, error) {
			control.requested.Store(true)
			<-ctx.Done()
			if input.IsYieldCancel() {
				t.Error("remote stop was classified as yield")
			}
			return StepResult{Outcome: StepStopped}, ctx.Err()
		})
		runner.Stores.RunControl = control
		if err := runner.ExecuteStep(t.Context(), "current"); err != nil || status != Stopped {
			t.Fatalf("remote stop persisted %q, error %v", status, err)
		}
	})
}

func TestStepRunnerYieldsOnBudgetOrShutdown(t *testing.T) {
	for _, cause := range []string{"budget", "shutdown", "lease loss"} {
		t.Run(cause, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, shutdown := context.WithCancel(t.Context())
				defer shutdown()
				var operations []string
				store := &stepStoreFixture{
					claim: func(id, _ string, _ time.Time) *Run { return claimedStep(id) },
					renew: func(_, _ string, _ time.Time) bool { return false },
					save: func(c StepCheckpoint) error {
						if c.StepIndex != 1 {
							t.Errorf("saved index %d", c.StepIndex)
						}
						operations = append(operations, "save")
						return nil
					},
					yield: func(id, _ string, index int) error {
						if id != "current" || index != 1 {
							t.Errorf("yielded %s step %d", id, index)
						}
						operations = append(operations, "yield")
						return nil
					},
				}
				runner := stepRunnerFixture(store, func(stepCtx context.Context, input Input, _ sandbox.Workspace) (StepResult, error) {
					if cause == "shutdown" {
						shutdown()
					}
					<-stepCtx.Done()
					if !input.IsYieldCancel() {
						t.Error("interrupted step was classified as a user stop")
					}
					return StepResult{Outcome: StepYielded, StepIndex: 1, Checkpoint: &StepCheckpoint{StepIndex: 1}}, nil
				})
				switch cause {
				case "budget":
					runner.StepBudget = time.Second
				case "lease loss":
					runner.LeaseTTL = 3 * time.Second
				}
				runner.Dispatcher = recordStep(func(ctx context.Context, event StepEvent) error {
					if ctx.Err() != nil || event.RunID != "current" {
						t.Errorf("dispatched %+v with %v", event, ctx.Err())
					}
					operations = append(operations, "dispatch")
					return nil
				})
				if err := runner.ExecuteStep(ctx, "current"); err != nil || !slices.Equal(operations, []string{"save", "yield", "dispatch"}) {
					t.Fatalf("step performed %v, error %v", operations, err)
				}
			})
		})
	}
}

type stepServiceRepository struct {
	TurnRepository
	SessionRepository
	PreferenceRepository
	TranscriptRepository
	workspaceTestRepository
}

func (stepServiceRepository) SessionProject(context.Context, string, string) (string, error) {
	return "", nil
}

func (stepServiceRepository) TurnAdmission(context.Context, string, string) (TurnAdmission, error) {
	return TurnAdmission{Policy: sandbox.Shared}, nil
}

func (stepServiceRepository) Enqueue(_ context.Context, item Run, _ string, _ bool) (Run, error) {
	return item, nil
}

func (stepServiceRepository) TranscriptPage(context.Context, string, string, int) (*Transcript, error) {
	return nil, nil
}

func TestServiceDispatchesAdmittedTurnsAndThrottlesRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sweeps int
		store := &stepStoreFixture{
			sweep: func() []Run {
				sweeps++
				return []Run{{ID: "expired"}}
			},
			eligible: []Run{{ID: "expired"}, {ID: "orphan"}},
		}
		runner := stepRunnerFixture(store, nil)
		repo := stepServiceRepository{}
		events := make(chan string, 8)
		dispatch := recordStep(func(_ context.Context, event StepEvent) error { events <- event.RunID; return nil })
		stores := ServiceStores{
			Sessions: repo, Turns: repo, Transcripts: repo, Admission: repo, Projects: repo, Steps: store, Dispatcher: dispatch,
		}
		service := NewService(stores, runner.Resolve, func() string { return "admitted" }, runner.Controls, nil, DefaultWorkspaceTimeouts())
		if _, err := service.Submit(t.Context(), "owner", "session", "Run this", Payload{}, false); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if _, err := service.TranscriptPage(t.Context(), "owner", "session", 0); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		got := []string{<-events, <-events, <-events}
		slices.Sort(got)
		if sweeps != 1 || !slices.Equal(got, []string{"admitted", "expired", "orphan"}) {
			t.Fatalf("initial dispatch = %v, sweeps = %d", got, sweeps)
		}
		time.Sleep(lazyStepSweepInterval)
		if _, err := service.TranscriptPage(t.Context(), "owner", "session", 0); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if sweeps != 2 {
			t.Fatalf("sweep did not refresh after the throttle window, sweeps = %d", sweeps)
		}
	})
}

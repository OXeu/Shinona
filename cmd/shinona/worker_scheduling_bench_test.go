//go:build !nosqlite

package main

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

type benchmarkAgentInterval struct {
	prompt     string
	start, end time.Time
	history    int
}

type benchmarkTimedAgent struct {
	intervals chan benchmarkAgentInterval
}

func (a benchmarkTimedAgent) Run(ctx context.Context, input run.Input, _ sandbox.Workspace) (run.Result, error) {
	start := time.Now()
	timer := time.NewTimer(25 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return run.Result{}, ctx.Err()
	case <-timer.C:
		a.intervals <- benchmarkAgentInterval{prompt: input.Prompt, start: start, end: time.Now(), history: len(input.History)}
		return run.Result{}, nil
	}
}

type benchmarkSchedulingRepository struct {
	run.WorkerRepository
	completions chan run.Status
}

type schedulingTestRepository struct {
	run.WorkerRepository
	idle chan struct{}
}

func (r schedulingTestRepository) ClaimNext(ctx context.Context, now time.Time) (*run.Run, error) {
	item, err := r.WorkerRepository.ClaimNext(ctx, now)
	if item == nil && err == nil {
		select {
		case r.idle <- struct{}{}:
		default:
		}
	}
	return item, err
}

func TestWorkerRunsIndependentSessionsWithoutWaiting(t *testing.T) {
	agent := benchmarkSteeringAgent{input: make(chan run.Input, 4), release: make(chan struct{})}
	a := newCoreBenchmarkAPI(t, agent)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	repo := schedulingTestRepository{a.repo.Conversations, make(chan struct{}, 1)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		run.NewWorker(
			repo, a.repo.Projects, a.resolve, a.logger, a.controls, run.DefaultWorkerConcurrency,
			run.DefaultWorkspaceTimeouts(),
		).Serve(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	select {
	case <-repo.idle:
	case <-ctx.Done():
		t.Fatal("worker did not reach the idle queue")
	}
	project, err := a.service.CreateProject(ctx, a.owner, "Independent workspace")
	if err != nil {
		t.Fatal(err)
	}
	account, err := auth.New(a.repo.Accounts, uuid.NewString).
		OAuthUser(ctx, auth.Identity{Issuer: "https://benchmark.example.invalid", Subject: "parallel@example.invalid", Email: "parallel@example.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := a.service.CreateSession(ctx, account.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	waitStart := func() string {
		t.Helper()
		select {
		case input := <-agent.input:
			return input.Prompt
		case <-ctx.Done():
			t.Fatal("worker did not start eligible work before the periodic fallback")
			return ""
		}
	}
	submit := func(owner, session, text string) {
		t.Helper()
		if _, err := a.service.Submit(ctx, owner, session, text, run.Payload{}, false); err != nil {
			t.Fatal(err)
		}
	}
	submit(a.owner, a.session(t, ""), "held")
	if start := waitStart(); start != "held" {
		t.Fatalf("unexpected first turn: %s", start)
	}
	submit(a.owner, a.session(t, ""), "same project")
	submit(a.owner, a.session(t, project.ID), "named project")
	submit(account.ID, other.ID, "other account")
	// Every session starts while the first turn still runs, including the
	// session that shares the default project with the first turn.
	started := map[string]bool{}
	for range 3 {
		started[waitStart()] = true
	}
	for _, want := range []string{"same project", "named project", "other account"} {
		if !started[want] {
			t.Fatalf("session %q waited for another session: %+v", want, started)
		}
	}
	close(agent.release)
}

func (r benchmarkSchedulingRepository) Complete(ctx context.Context, id string, completion run.Completion) error {
	err := r.WorkerRepository.Complete(ctx, id, completion)
	if err != nil {
		r.completions <- run.Failed
	} else {
		r.completions <- completion.Status
	}
	return err
}

func benchmarkWorkerScheduling(b *testing.B) {
	for _, fixture := range []struct {
		name        string
		sameSession bool
	}{{"SameSession", true}, {"SeparateAccounts", false}} {
		b.Run(fixture.name, func(b *testing.B) {
			benchmarkWorkerPair(b, fixture.sameSession)
		})
	}
}

func benchmarkWorkerPair(b *testing.B, sameSession bool) {
	agent := benchmarkTimedAgent{intervals: make(chan benchmarkAgentInterval, 2)}
	a := newCoreBenchmarkAPI(b, agent)
	secondOwner := a.owner
	if !sameSession {
		accounts := auth.New(a.repo.Accounts, uuid.NewString)
		account, err := accounts.OAuthUser(b.Context(), auth.Identity{Issuer: "https://benchmark.example.invalid", Subject: "second-benchmark@example.invalid", Email: "second-benchmark@example.invalid"})
		if err != nil {
			b.Fatal(err)
		}
		secondOwner = account.ID
	}
	repo := benchmarkSchedulingRepository{WorkerRepository: a.repo.Conversations, completions: make(chan run.Status, 2)}
	ctx, cancel := context.WithCancel(b.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		run.NewWorker(
			repo, a.repo.Projects, a.resolve, a.logger, a.controls, run.DefaultWorkerConcurrency,
			run.DefaultWorkspaceTimeouts(),
		).Serve(ctx)
	}()
	b.Cleanup(func() {
		cancel()
		<-done
	})
	var overlap int
	var startDelay time.Duration
	for b.Loop() {
		b.StopTimer()
		first := a.session(b, "")
		second := first
		if !sameSession {
			session, err := a.service.CreateSession(ctx, secondOwner, "")
			if err != nil {
				b.Fatal(err)
			}
			second = session.ID
		}
		b.StartTimer()
		submittedAt := time.Now()
		if _, err := a.service.Submit(ctx, a.owner, first, "first", run.Payload{}, false); err != nil {
			b.Fatal(err)
		}
		if _, err := a.service.Submit(ctx, secondOwner, second, "second", run.Payload{}, sameSession); err != nil {
			b.Fatal(err)
		}
		timeout := time.NewTimer(5 * time.Second)
		for range 2 {
			select {
			case status := <-repo.completions:
				if status != run.Succeeded {
					b.Fatalf("fixture run ended with status %s", status)
				}
			case <-timeout.C:
				b.Fatal("worker did not complete both fixture runs")
			}
		}
		timeout.Stop()
		left, right := <-agent.intervals, <-agent.intervals
		concurrent := left.start.Before(right.end) && right.start.Before(left.end)
		if sameSession && (concurrent || left.prompt != "first" || right.history != 1) {
			b.Fatalf("same-session turns did not run in submission order: %+v, %+v", left, right)
		}
		if concurrent {
			overlap++
		}
		startDelay += min(left.start.Sub(submittedAt), right.start.Sub(submittedAt))
	}
	b.ReportMetric(100*float64(overlap)/float64(b.N), "overlap-%")
	b.ReportMetric(float64(startDelay.Microseconds())/float64(b.N), "start-us/op")
}

package main

import (
	"context"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/run"
)

// A project is one sandbox, and a sandbox is a computer. Several sessions run
// their own agents in it at the same time. A running turn must never make
// another session wait, even when both sessions use the same project.
func TestWorkerRunsSessionsOfOneProjectAtTheSameTime(t *testing.T) {
	agent := benchmarkSteeringAgent{input: make(chan run.Input, 8), release: make(chan struct{})}
	a := newCoreBenchmarkAPI(t, agent)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		run.NewWorker(
			a.repo.Conversations, a.repo.Projects, a.resolve, a.logger, a.controls, run.DefaultWorkerConcurrency,
			run.DefaultWorkspaceTimeouts(),
		).Serve(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	project, err := a.service.CreateProject(ctx, a.owner, "Shared sandbox")
	if err != nil {
		t.Fatal(err)
	}
	sessions := map[string]string{
		"default project": a.session(t, ""),
		"named project":   a.session(t, project.ID),
		"same project":    a.session(t, project.ID),
	}
	submit := func(session, prompt string) {
		t.Helper()
		if _, err := a.service.Submit(ctx, a.owner, session, prompt, run.Payload{}, false); err != nil {
			t.Fatal(err)
		}
	}
	// The first turn keeps running. The other sessions must still start.
	submit(sessions["default project"], "held")
	started := map[string]bool{}
	select {
	case input := <-agent.input:
		started[input.Prompt] = true
	case <-ctx.Done():
		t.Fatal("the first turn did not start")
	}
	for name, session := range sessions {
		if name == "default project" {
			continue
		}
		submit(session, name)
	}
	for range 2 {
		select {
		case input := <-agent.input:
			started[input.Prompt] = true
		case <-ctx.Done():
			t.Fatalf("a session waited for another session in the same project: %+v", started)
		}
	}
	for _, want := range []string{"named project", "same project"} {
		if !started[want] {
			t.Fatalf("session %q did not run at the same time as the held turn: %+v", want, started)
		}
	}
	close(agent.release)
}

//go:build !nosqlite

package main

import (
	"context"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/run"
)

// A project is one sandbox, and a sandbox is a computer. Many sessions run
// their own agents in it at the same time. A running turn must never make
// another session of the same project wait. This covers the default project,
// which is also a project.
func TestWorkerRunsManySessionsOfOneProjectAtTheSameTime(t *testing.T) {
	for _, project := range []struct {
		name  string
		named bool
	}{
		{name: "default project"},
		{name: "named project", named: true},
	} {
		t.Run(project.name, func(t *testing.T) {
			agent := benchmarkSteeringAgent{input: make(chan run.Input, 8), release: make(chan struct{})}
			a := newCoreBenchmarkAPI(t, agent)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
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

			projectID := ""
			if project.named {
				created, err := a.service.CreateProject(ctx, a.owner, "Shared sandbox")
				if err != nil {
					t.Fatal(err)
				}
				projectID = created.ID
			}
			// Both sessions belong to the same project. One turn keeps running,
			// and the other session must still start.
			held := a.session(t, projectID)
			second := a.session(t, projectID)
			submit := func(session, prompt string) {
				t.Helper()
				if _, err := a.service.Submit(ctx, a.owner, session, prompt, run.Payload{}, false); err != nil {
					t.Fatal(err)
				}
			}
			submit(held, "held")
			select {
			case input := <-agent.input:
				if input.Prompt != "held" {
					t.Fatalf("unexpected first turn: %s", input.Prompt)
				}
			case <-ctx.Done():
				t.Fatal("the first turn did not start")
			}
			submit(second, "second")
			select {
			case input := <-agent.input:
				if input.Prompt != "second" {
					t.Fatalf("unexpected second turn: %s", input.Prompt)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("the second session in the same %s waited for the first turn", project.name)
			}
			close(agent.release)
		})
	}
}

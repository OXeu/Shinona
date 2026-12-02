package rest

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"uuid"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

func TestDeletePinAgentClosesSessionTerminals(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	project := decode[projectResponse](t, f.request(t, "alice", http.MethodPost, "/projects",
		map[string]string{"name": "Automation project"}, http.StatusCreated))
	agent := f.create(t, map[string]string{"name": "Automation", "projectId": project.ID}).PinAgent
	var closed bool
	provider := pinAgentTerminalProvider{open: func(spec sandbox.Spec) sandbox.Workspace {
		if spec.OwnerID != "alice" || spec.ProjectID != project.ID || spec.SessionID != agent.SessionID {
			t.Fatalf("terminal workspace scoped to %+v", spec)
		}
		return pinAgentTerminalWorkspace{exec: func(ctx context.Context, cmd sandbox.Command) {
			if len(cmd.Args) != 5 || cmd.Args[2] != "terminal-close-session" || cmd.Args[4] != agent.SessionID {
				t.Fatalf("unexpected terminal command: %+v", cmd)
			}
			if _, err := f.db.Conversations.SessionProject(ctx, "alice", agent.SessionID); !errors.Is(err, run.ErrSession) {
				t.Fatalf("backing session during terminal cleanup: %v", err)
			}
			closed = true
		}}
	}}
	resolve := func(context.Context, string, string) (run.Target, error) {
		return run.Target{Provider: provider}, nil
	}
	newID := func() string { return uuid.New().String() }
	service := run.NewService(f.db.RunStores(), resolve, newID, &run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
	h := &handler{service: service, pinAgents: &PinAgentServices{Agents: pinagent.Service{Store: f.db.PinAgents}}}
	ctx := auth.WithUser(t.Context(), auth.User{ID: "alice"})
	if err := h.deletePinAgent(ctx, resourceID{ID: agent.ID}); err != nil {
		t.Fatal(err)
	}
	if !closed {
		t.Fatal("terminal cleanup did not run")
	}
}

type pinAgentTerminalProvider struct {
	sandbox.Provider
	open func(sandbox.Spec) sandbox.Workspace
}

func (p pinAgentTerminalProvider) OpenProject(_ context.Context, spec sandbox.Spec) (sandbox.Workspace, error) {
	return p.open(spec), nil
}

type pinAgentTerminalWorkspace struct {
	sandbox.Workspace
	exec func(context.Context, sandbox.Command)
}

func (w pinAgentTerminalWorkspace) Exec(ctx context.Context, cmd sandbox.Command) (sandbox.Result, error) {
	w.exec(ctx, cmd)
	return sandbox.Result{Stdout: "OK\n"}, nil
}

func (pinAgentTerminalWorkspace) Close(context.Context) error { return nil }

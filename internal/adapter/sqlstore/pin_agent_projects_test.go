package sqlstore

import (
	"errors"
	"testing"

	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

func TestPinAgentDedicatedProject(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	seedAccounts(t, db, pinOwner, otherPinOwner)
	ctx := t.Context()
	agent := pinagent.Agent{
		ID: "agent", OwnerID: pinOwner, SessionID: "session", Name: "Agent",
		ProjectID: "project", NewProjectName: "Dedicated",
	}
	created, err := db.PinAgents.CreatePinAgent(ctx, agent)
	if err != nil || created.ProjectID != agent.ProjectID || created.NewProjectName != agent.NewProjectName {
		t.Fatalf("created agent: %+v, %v", created, err)
	}
	project, err := db.Projects.Project(ctx, pinOwner, agent.ProjectID)
	if err != nil || project.Name != agent.NewProjectName {
		t.Fatalf("created project: %+v, %v", project, err)
	}
	if id, err := db.Conversations.SessionProject(ctx, pinOwner, agent.SessionID); err != nil || id != agent.ProjectID {
		t.Fatalf("session project: %q, %v", id, err)
	}
	if _, err := db.Projects.Project(ctx, otherPinOwner, agent.ProjectID); !errors.Is(err, run.ErrProject) {
		t.Fatalf("cross-owner project: %v", err)
	}

	for _, test := range []struct {
		name                                  string
		id, sessionID, projectID, projectName string
		want                                  error
	}{
		{"duplicate project name", "other-agent", "other-session", "other-project", "Dedicated", run.ErrProjectExists},
		{"duplicate agent", agent.ID, "unused-session", "unused-project", "Unused", pinagent.ErrConflict},
		{"missing project ID", "missing-agent", "missing-session", "", "Missing", pinagent.ErrInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			_, err := db.PinAgents.CreatePinAgent(ctx, pinagent.Agent{
				ID: test.id, OwnerID: pinOwner, SessionID: test.sessionID, Name: "Other",
				ProjectID: test.projectID, NewProjectName: test.projectName,
			})
			if !errors.Is(err, test.want) {
				t.Fatalf("create error: %v, want %v", err, test.want)
			}
			if _, err := db.Conversations.SessionProject(ctx, pinOwner, test.sessionID); !errors.Is(err, run.ErrSession) {
				t.Fatalf("rolled-back session: %v", err)
			}
			if _, err := db.Projects.Project(ctx, pinOwner, test.projectID); !errors.Is(err, run.ErrProject) {
				t.Fatalf("rolled-back project: %v", err)
			}
			agents, err := db.PinAgents.ListPinAgents(ctx, pinOwner)
			if err != nil || len(agents) != 1 || agents[0].ID != agent.ID {
				t.Fatalf("agent list after failure: %+v, %v", agents, err)
			}
		})
	}
}

func TestPinAgentDefaultProjectCreation(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	agent := createTestPin(t, db)
	ctx := t.Context()
	if id, err := db.Conversations.SessionProject(ctx, pinOwner, agent.SessionID); err != nil || id != "" {
		t.Fatalf("default session project: %q, %v", id, err)
	}
	if projects, err := db.Projects.Projects(ctx, pinOwner); err != nil || len(projects) != 0 {
		t.Fatalf("unexpected named projects: %+v, %v", projects, err)
	}
}

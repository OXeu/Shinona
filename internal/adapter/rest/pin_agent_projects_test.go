package rest

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

func TestPinAgentRESTDedicatedProject(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	for _, test := range []struct {
		input map[string]any
		name  string
	}{
		{map[string]any{"name": "  Report   Agent ", "createProject": true}, "Report Agent"},
		{map[string]any{"name": "Agent", "createProject": true, "projectName": "  Custom  Project ", "projectId": nil}, "Custom Project"},
		{map[string]any{"name": "Blank name", "createProject": true, "projectName": " ", "projectId": ""}, "Blank name"},
	} {
		t.Run(test.name, func(t *testing.T) {
			created := f.create(t, test.input)
			if created.Project == nil || created.Project.ID == "" || created.Project.Name != test.name ||
				created.PinAgent.ProjectID == nil || *created.PinAgent.ProjectID != created.Project.ID {
				t.Fatalf("unexpected dedicated project response: %+v", created)
			}
			projects := decode[[]projectResponse](t, f.request(t, "alice", http.MethodGet, "/projects", nil, http.StatusOK))
			if !slices.Contains(projects, *created.Project) {
				t.Fatalf("created project missing from project list: %+v", projects)
			}
			id, err := f.db.Conversations.SessionProject(t.Context(), "alice", created.PinAgent.SessionID)
			if err != nil || id != created.Project.ID {
				t.Fatalf("backing session project: %q, %v", id, err)
			}
		})
	}
}

func TestPinAgentRESTDedicatedProjectConflict(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	created := f.create(t, map[string]any{"name": "Existing", "createProject": true})
	var ids []string
	newID := f.pins.Agents.NewID
	f.pins.Agents.NewID = func() string {
		id := newID()
		ids = append(ids, id)
		return id
	}
	checkCode(t, f.request(t, "alice", http.MethodPost, "/pin-agents", map[string]any{
		"name": "Duplicate", "createProject": true, "projectName": " Existing ",
	}, http.StatusConflict), "PROJECT_NAME_EXISTS")
	if len(ids) != 3 {
		t.Fatalf("expected three generated IDs, got %v", ids)
	}
	if _, err := f.db.PinAgents.GetPinAgent(t.Context(), "alice", ids[0]); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("orphan agent: %v", err)
	}
	if _, err := f.db.Conversations.SessionProject(t.Context(), "alice", ids[1]); !errors.Is(err, run.ErrSession) {
		t.Fatalf("orphan session: %v", err)
	}
	projects := decode[[]projectResponse](t, f.request(t, "alice", http.MethodGet, "/projects", nil, http.StatusOK))
	if len(projects) != 1 || projects[0] != *created.Project {
		t.Fatalf("unexpected projects after conflict: %+v", projects)
	}
}

func TestPinAgentRESTDedicatedProjectValidation(t *testing.T) {
	f := newPinAgentRESTFixture(t)
	created := f.create(t, map[string]any{"name": "Existing", "createProject": true})
	for _, test := range []struct {
		input map[string]any
		code  string
	}{
		{map[string]any{"name": "Agent", "createProject": true, "projectName": strings.Repeat("界", 81)}, "INVALID_PROJECT_NAME"},
		{map[string]any{"name": "Agent", "createProject": true, "projectId": created.Project.ID}, "PIN_AGENT_INVALID"},
		{map[string]any{"name": "Agent", "projectName": "Custom"}, "PIN_AGENT_INVALID"},
	} {
		checkCode(t, f.request(t, "alice", http.MethodPost, "/pin-agents", test.input, http.StatusBadRequest), test.code)
	}
	for _, input := range []map[string]any{
		{"createProject": true},
		{"projectName": ""},
		{"projectName": "Custom"},
	} {
		checkCode(t, f.request(t, "alice", http.MethodPatch, "/pin-agents/"+created.PinAgent.ID,
			input, http.StatusBadRequest), "PIN_AGENT_INVALID")
	}
}

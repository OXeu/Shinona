package sqlstore

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/OXeu/shinona/internal/adapter/demo"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

const pinOwner = "alice"
const otherPinOwner = "bob"

func openPinStore(t *testing.T, dsn string) *Database {
	t.Helper()
	db, err := Open(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func createTestPin(t *testing.T, db *Database) pinagent.Agent {
	t.Helper()
	seedAccounts(t, db, pinOwner, otherPinOwner)
	agent, err := db.PinAgents.CreatePinAgent(t.Context(), pinagent.Agent{
		ID: "agent", OwnerID: pinOwner, SessionID: "agent-session", Name: "Automation",
		EnabledTools: []string{"read"}, EnabledPlugins: []string{"a2a", "webhook"}, MCPServers: []string{"calendar"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if agent.ProjectID != "" || agent.NewProjectName != "" {
		t.Fatalf("unexpected default project: %+v", agent)
	}
	return agent
}

func TestPinAgentSessionLifecycle(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	agent := createTestPin(t, db)
	ctx := t.Context()
	store := db.PinAgents
	newSession(t, db, pinOwner, "regular-session")
	snapshot, err := db.Conversations.SessionListSnapshot(ctx, pinOwner, nil, 30)
	if err != nil || len(snapshot.Sessions) != 1 || snapshot.Sessions[0].ID != "regular-session" {
		t.Fatalf("unexpected chat sessions: %+v, %v", snapshot.Sessions, err)
	}
	assertPinAgentSelection(t, db, agent)
	assertPinAgentUpdate(t, db, agent)

	runID := 0
	resolve := func(context.Context, string, string) (run.Target, error) {
		return run.Target{
			Name: "demo", Provider: demo.Provider{}, ResolveAgent: func(context.Context, string) (run.Agent, error) {
				return demo.Agent{}, nil
			},
		}, nil
	}
	service := run.NewService(db.RunStores(), resolve, func() string {
		runID++
		return fmt.Sprint("agent-turn-", runID)
	}, &run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
	first := assertPinAgentTurns(t, db, service, agent)
	task, err := store.CreateA2ATask(ctx, pinagent.A2ATask{ID: "task", OwnerID: pinOwner, PinAgentID: agent.ID, RunID: first.ID})
	if err != nil {
		t.Fatal(err)
	}
	hook := createPinWebhook(t, store, agent, "hook", nil, 0)
	if err := store.DeletePinAgent(ctx, pinOwner, agent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetPinAgent(ctx, pinOwner, agent.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("deleted agent: %v", err)
	}
	if _, err := db.Conversations.FindTurn(ctx, pinOwner, agent.SessionID, first.ID); !errors.Is(err, run.ErrSession) {
		t.Errorf("cascaded turn: %v", err)
	}
	if _, err := store.GetA2ATask(ctx, pinOwner, task.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("cascaded task: %v", err)
	}
	if _, err := store.GetWebhook(ctx, pinOwner, hook.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("cascaded webhook: %v", err)
	}
}

func TestArchiveSessionRejectsPinAgentBackingSession(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	agent := createTestPin(t, db)
	ctx := t.Context()
	if err := db.Conversations.ArchiveSession(ctx, pinOwner, agent.SessionID, time.Now().UTC()); !errors.Is(err, run.ErrSession) {
		t.Fatalf("archive Pin Agent backing session: %v", err)
	}
	stored, err := db.PinAgents.GetPinAgent(ctx, pinOwner, agent.ID)
	if err != nil || stored.SessionID != agent.SessionID || stored.Name != agent.Name {
		t.Fatalf("Pin Agent after archive attempt: %+v, %v", stored, err)
	}
	if _, err := db.Conversations.SessionProject(ctx, pinOwner, agent.SessionID); err != nil {
		t.Fatalf("backing session after archive attempt: %v", err)
	}
}

func TestPinAgentsHideArchivedBackingSessions(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	agent := createTestPin(t, db)
	ctx := t.Context()
	if err := sessionScope(db.db.WithContext(ctx), pinOwner).Where("id = ?", agent.SessionID).
		UpdateColumn("archived_at", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	agents, err := db.PinAgents.ListPinAgents(ctx, pinOwner)
	if err != nil || len(agents) != 0 {
		t.Fatalf("list Pin Agents with archived backing session: %+v, %v", agents, err)
	}
	if _, err := db.PinAgents.GetPinAgentBySession(ctx, pinOwner, agent.SessionID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("lookup Pin Agent with archived backing session: %v", err)
	}
}

func TestPinAgentA2ATokenLookup(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	agent := createTestPin(t, db)
	ctx := t.Context()
	if _, err := db.PinAgents.GetPinAgentByA2ATokenHash(ctx, agent.ID, ""); !errors.Is(err, pinagent.ErrUnauthorized) {
		t.Fatalf("lookup before issuing a token: %v", err)
	}
	_, hash := pinagent.GenerateToken("a2a_")
	if _, err := db.PinAgents.RotatePinAgentA2AToken(ctx, agent.OwnerID, agent.ID, hash); err != nil {
		t.Fatal(err)
	}
	got, err := db.PinAgents.GetPinAgentByA2ATokenHash(ctx, agent.ID, hash)
	if err != nil || got.OwnerID != agent.OwnerID || got.SessionID != agent.SessionID || got.A2ATokenHash != hash {
		t.Fatalf("lookup with valid token: agent %q, error %v", got.ID, err)
	}
	if _, err := db.PinAgents.GetPinAgentByA2ATokenHash(ctx, "missing", hash); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("missing agent: %v", err)
	}
	_, rotated := pinagent.GenerateToken("a2a_")
	if _, err := db.PinAgents.RotatePinAgentA2AToken(ctx, agent.OwnerID, agent.ID, rotated); err != nil {
		t.Fatal(err)
	}
	if _, err := db.PinAgents.GetPinAgentByA2ATokenHash(ctx, agent.ID, hash); !errors.Is(err, pinagent.ErrUnauthorized) {
		t.Errorf("lookup after rotation with the revoked token: %v", err)
	}
}

func assertPinAgentSelection(t *testing.T, db *Database, agent pinagent.Agent) {
	t.Helper()
	ctx := t.Context()
	store := db.PinAgents
	list, err := store.ListPinAgents(ctx, pinOwner)
	if err != nil || len(list) != 1 || list[0].ID != agent.ID {
		t.Fatalf("agent list: %+v, %v", list, err)
	}
	list, err = store.ListPinAgents(ctx, otherPinOwner)
	if err != nil || len(list) != 0 {
		t.Fatalf("other owner's agent list: %+v, %v", list, err)
	}
	state, err := db.Conversations.TranscriptState(ctx, pinOwner, agent.SessionID)
	if err != nil || state == nil || state.Session.Title != agent.Name || !state.Session.CustomTitle {
		t.Fatalf("agent session: %+v, %v", state, err)
	}
	loaded, err := store.GetPinAgentBySession(ctx, pinOwner, agent.SessionID)
	if err != nil || loaded.ID != agent.ID || !slices.Equal(loaded.EnabledTools, []string{"read"}) ||
		!slices.Equal(loaded.EnabledPlugins, []string{"a2a", "webhook"}) || !slices.Equal(loaded.MCPServers, []string{"calendar"}) {
		t.Fatalf("agent by session: %+v, %v", loaded, err)
	}
	if _, err := store.GetPinAgentBySession(ctx, otherPinOwner, agent.SessionID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("cross-owner agent lookup: %v", err)
	}
	duplicate := agent
	duplicate.SessionID = "unused-session"
	if _, err := store.CreatePinAgent(ctx, duplicate); !errors.Is(err, pinagent.ErrConflict) {
		t.Errorf("duplicate agent: %v", err)
	}
	if _, err := db.Conversations.SessionProject(ctx, pinOwner, duplicate.SessionID); !errors.Is(err, run.ErrSession) {
		t.Errorf("rolled-back session: %v", err)
	}
}

func assertPinAgentUpdate(t *testing.T, db *Database, agent pinagent.Agent) {
	t.Helper()
	ctx := t.Context()
	store := db.PinAgents
	project := run.Project{ID: "project", OwnerID: pinOwner, Name: "Project"}
	if err := db.Projects.CreateProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	_, err := store.UpdatePinAgent(ctx, pinOwner, agent.ID, pinagent.AgentDraft{ProjectID: new("missing")})
	if !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("nonexistent project: %v", err)
	}
	updated, err := store.UpdatePinAgent(ctx, pinOwner, agent.ID, pinagent.AgentDraft{
		Name: new("Renamed"), ProjectID: &project.ID, EnabledTools: new([]string{}),
	})
	if err != nil || updated.Name != "Renamed" || updated.ProjectID != project.ID || len(updated.EnabledTools) != 0 ||
		!slices.Equal(updated.MCPServers, agent.MCPServers) {
		t.Fatalf("update agent: %+v, %v", updated, err)
	}
	state, err := db.Conversations.TranscriptState(ctx, pinOwner, agent.SessionID)
	if err != nil || state == nil || state.Session.Title != updated.Name || state.Session.ProjectID != project.ID {
		t.Fatalf("updated session: %+v, %v", state, err)
	}
	_, hash := pinagent.GenerateToken("a2a_")
	rotated, err := store.RotatePinAgentA2AToken(ctx, pinOwner, agent.ID, hash)
	if err != nil || rotated.A2ATokenHash != hash {
		t.Errorf("rotate A2A token: %v", err)
	}
	if _, err := store.RotatePinAgentA2AToken(ctx, otherPinOwner, agent.ID, hash); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("cross-owner A2A rotation: %v", err)
	}
}

func assertPinAgentTurns(t *testing.T, db *Database, service *run.Service, agent pinagent.Agent) run.Run {
	t.Helper()
	ctx := t.Context()
	system := run.SystemMessage{Kind: "a2a", Title: "A2A request", PathHops: []string{"upstream"}}
	_, err := service.SubmitSystem(ctx, pinOwner, agent.SessionID, "", run.SystemMessage{}, agent.RunOptions())
	if !errors.Is(err, run.ErrInvalidPrompt) {
		t.Fatalf("empty event without metadata: %v", err)
	}
	first, err := service.SubmitSystem(ctx, pinOwner, agent.SessionID, "", system, agent.RunOptions())
	if err != nil || first.Prompt != "" || first.Status != run.Queued {
		t.Fatalf("queued system turn: %+v, %v", first, err)
	}
	input := strings.Repeat("界", run.MaxPromptCharacters+1)
	second, err := service.SubmitSystem(ctx, pinOwner, agent.SessionID, input, system, agent.RunOptions())
	if err != nil || utf8.RuneCountInString(second.Prompt) != run.MaxPromptCharacters || !utf8.ValidString(second.Prompt) {
		t.Fatalf("queued long event = %d runes, %v", utf8.RuneCountInString(second.Prompt), err)
	}
	if err := db.PinAgents.DeletePinAgent(ctx, pinOwner, agent.ID); !errors.Is(err, pinagent.ErrBusy) {
		t.Fatalf("delete with queued turns: %v", err)
	}
	if hops, err := service.ActiveTurnPathHops(ctx, pinOwner, agent.SessionID); err != nil || len(hops) != 0 {
		t.Fatalf("queued turn reported active hops: %v, %v", hops, err)
	}
	claimed, err := db.Conversations.ClaimStep(ctx, "", "test-worker", first.CreatedAt, time.Hour)
	if err != nil || claimed == nil || claimed.ID != first.ID {
		t.Fatalf("claim: %+v, %v", claimed, err)
	}
	hops, err := service.ActiveTurnPathHops(ctx, pinOwner, agent.SessionID)
	if err != nil || !slices.Equal(hops, []string{"upstream"}) {
		t.Fatalf("active turn hops: %v, %v", hops, err)
	}
	if other, err := service.ActiveTurnPathHops(ctx, otherPinOwner, agent.SessionID); err != nil || len(other) != 0 {
		t.Fatalf("cross-owner active hops: %v, %v", other, err)
	}
	if err := db.PinAgents.DeletePinAgent(ctx, pinOwner, agent.ID); !errors.Is(err, pinagent.ErrBusy) {
		t.Fatalf("delete with running turn: %v", err)
	}
	expiring, cancelWait := context.WithTimeout(ctx, 10*time.Millisecond)
	_, err = service.WaitRun(expiring, pinOwner, agent.SessionID, first.ID)
	cancelWait()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait with a deadline: %v", err)
	}
	if err := db.Conversations.RequestStop(ctx, pinOwner, agent.SessionID, second.ID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		timer := time.NewTimer(25 * time.Millisecond)
		defer timer.Stop()
		<-timer.C
		finished <- db.Conversations.CompleteStep(waitCtx, first.ID, "test-worker", run.Completion{
			Status: run.Succeeded, UpdatedAt: time.Now().UTC(), Output: "reply",
		})
	}()
	got, err := service.WaitRun(waitCtx, pinOwner, agent.SessionID, first.ID)
	if completedErr := <-finished; completedErr != nil {
		t.Fatal(completedErr)
	}
	if err != nil || got.Status != run.Succeeded || got.Output != "reply" {
		t.Fatalf("wait result: %+v, %v", got, err)
	}
	if _, err := service.WaitRun(waitCtx, otherPinOwner, agent.SessionID, first.ID); !errors.Is(err, run.ErrSession) {
		t.Errorf("cross-owner wait: %v", err)
	}
	history, err := db.Conversations.History(ctx, second, 0)
	if err != nil || len(history) != 1 || history[0].System == nil || !slices.Equal(history[0].System.PathHops, []string{"upstream"}) {
		t.Fatalf("system turn history: %+v, %v", history, err)
	}
	updated, err := db.PinAgents.GetPinAgent(ctx, pinOwner, agent.ID)
	if err != nil || updated.Active || !updated.Unread || updated.TurnCount != 2 {
		t.Fatalf("agent activity: %+v, %v", updated, err)
	}
	return first
}

func TestPinAgentA2APersistence(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	agent := createTestPin(t, db)
	ctx := t.Context()
	store := db.PinAgents
	peer, err := store.CreateA2APeer(ctx, pinagent.A2APeer{ID: "peer", OwnerID: pinOwner, AuthToken: "secret", Enabled: true})
	if err != nil || !peer.HasAuthToken || !peer.Enabled {
		t.Fatalf("create peer: %+v, %v", peer, err)
	}
	peers, err := store.ListA2APeers(ctx, pinOwner)
	if err != nil || len(peers) != 1 || peers[0].ID != peer.ID || !peers[0].HasAuthToken {
		t.Fatalf("list peers: %+v, %v", peers, err)
	}
	peer.Enabled, peer.AuthToken, peer.LastError = false, "", "error"
	peer, err = store.UpdateA2APeer(ctx, peer)
	if err != nil || peer.Enabled || peer.HasAuthToken || peer.LastError != "error" {
		t.Fatalf("update peer: %+v, %v", peer, err)
	}
	if _, err := store.GetA2APeer(ctx, otherPinOwner, peer.ID); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("cross-owner peer lookup: %v", err)
	}
	if err := store.DeleteA2APeer(ctx, pinOwner, peer.ID); err != nil {
		t.Fatal(err)
	}
	task := pinagent.A2ATask{ID: "task", OwnerID: otherPinOwner, PinAgentID: agent.ID, RequestText: "request"}
	if _, err := store.CreateA2ATask(ctx, task); !errors.Is(err, pinagent.ErrNotFound) {
		t.Errorf("cross-owner task link: %v", err)
	}
	task.OwnerID = pinOwner
	if _, err := store.CreateA2ATask(ctx, task); err != nil {
		t.Fatal(err)
	}
	task.RequestText, task.State, task.ReplyText = "", "completed", "reply"
	task, err = store.UpdateA2ATask(ctx, task)
	if err != nil || task.ReplyText != "reply" || task.State != "completed" || task.RequestText != "request" {
		t.Fatalf("update task: %+v, %v", task, err)
	}
	tasks, err := store.ListA2ATasks(ctx, pinOwner, agent.ID, 1)
	if err != nil || len(tasks) != 1 || tasks[0].ID != task.ID {
		t.Fatalf("list tasks: %+v, %v", tasks, err)
	}
}

func TestListPendingA2ATasks(t *testing.T) {
	db := openPinStore(t, dbtest.DSN(t))
	agent := createTestPin(t, db)
	ctx := t.Context()
	disabled, err := db.PinAgents.CreatePinAgent(ctx, pinagent.Agent{
		ID: "disabled-agent", OwnerID: otherPinOwner, SessionID: "disabled-session", Name: "Disabled",
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	for _, row := range []struct {
		id, state string
		agent     pinagent.Agent
		createdAt time.Time
	}{
		{"b", "working", agent, now},
		{"a", "submitted", agent, now},
		{"z", "working", agent, now.Add(-time.Hour)},
		{"completed", "completed", agent, now},
		{"failed", "failed", agent, now},
		{"canceled", "canceled", agent, now},
		{"disabled-working", "working", disabled, now},
		{"disabled-submitted", "submitted", disabled, now},
	} {
		task := pinagent.A2ATask{ID: row.id, State: row.state, OwnerID: row.agent.OwnerID, PinAgentID: row.agent.ID}
		if _, err := db.PinAgents.CreateA2ATask(ctx, task); err != nil {
			t.Fatal(err)
		}
		if err := db.db.Model(&a2aTaskRow{}).Where("id = ?", row.id).UpdateColumn("created_at", row.createdAt).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.db.Model(&userRow{}).Where("id = ?", disabled.OwnerID).UpdateColumn("disabled", true).Error; err != nil {
		t.Fatal(err)
	}
	tasks, err := db.PinAgents.ListPendingA2ATasks(ctx)
	if err != nil || len(tasks) != 3 || tasks[0].ID != "z" || tasks[1].ID != "a" || tasks[2].ID != "b" {
		t.Fatalf("list pending tasks: %+v, %v", tasks, err)
	}
}

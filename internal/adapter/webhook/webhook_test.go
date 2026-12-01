package webhook

import (
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

func TestWebhookTool(t *testing.T) {
	f := newFixture()
	tools := f.service.Tools(f.agent.OwnerID, f.agent.ID)
	if len(tools) != 1 || tools[0].Name != "webhook" {
		t.Fatalf("expected exactly one webhook tool, got %v", len(tools))
	}
	schema := decode[struct {
		Required   []string
		Properties map[string]struct {
			Enum []string
		}
	}](t, string(tools[0].Schema))
	actions := []string{"list", "get", "create", "update", "delete", "rotate"}
	if !slices.Equal(schema.Required, []string{"action"}) || !slices.Equal(schema.Properties["action"].Enum, actions) {
		t.Fatalf("unexpected action schema: %+v", schema)
	}
	execute := func(args map[string]any) string {
		t.Helper()
		result, err := tools[0].Execute(t.Context(), args)
		if err != nil || result.IsError {
			t.Fatalf("execute %v: %s (%v)", args, result.Text, err)
		}
		return result.Text
	}
	created := decode[toolIssuedWebhook](t, execute(map[string]any{
		"action": "create", "name": "  cron  ", "secret_mode": "bearer", "max_calls": float64(0),
	}))
	const origin = "https://shinona.example"
	token, validURL := strings.CutPrefix(created.URL, origin+hookPath)
	if created.ID == "" || created.Name != "cron" || !validURL || !strings.HasPrefix(token, "whk_") || created.Secret == "" ||
		created.SecretMode != "bearer" || created.CallCount != 0 || created.MaxCalls != 0 ||
		created.TimeoutSeconds != DefaultTimeoutSeconds || created.ExpiresAt == nil ||
		!created.ExpiresAt.Equal(f.service.now().Add(time.Hour)) {
		t.Fatalf("bad issued webhook: %+v", created)
	}
	list := execute(map[string]any{"action": "list"})
	get := execute(map[string]any{"action": "get", "id": created.ID})
	hooks := decode[[]pinagent.Webhook](t, list)
	hook := decode[pinagent.Webhook](t, get)
	if len(hooks) != 1 || hooks[0].ID != created.ID || hook.ID != created.ID {
		t.Fatalf("list = %s, get = %s", list, get)
	}
	for _, response := range []string{list, get} {
		for _, credential := range []string{created.Secret, token, pinagent.HashToken(token)} {
			if strings.Contains(response, credential) {
				t.Fatal("management response exposed a credential")
			}
		}
	}
	updated := decode[pinagent.Webhook](t, execute(map[string]any{
		"action": "update", "id": created.ID, "name": "updated", "timeout_seconds": 0, "max_calls": 3,
	}))
	if updated.Name != "updated" || updated.ExpiresAt != nil || updated.TimeoutSeconds != 0 || updated.MaxCalls != 3 {
		t.Fatalf("update = %+v", updated)
	}

	rotated := decode[toolIssuedWebhook](t, execute(map[string]any{"action": "rotate", "id": created.ID}))
	if rotated.ID != created.ID || rotated.URL == created.URL || rotated.Secret == created.Secret || rotated.Secret == "" ||
		rotated.Name != updated.Name || rotated.MaxCalls != updated.MaxCalls || rotated.SecretMode != created.SecretMode {
		t.Fatalf("rotate = %+v", rotated)
	}
	oldAuth := http.Header{"Authorization": {"Bearer " + created.Secret}}
	newAuth := http.Header{"Authorization": {"Bearer " + rotated.Secret}}
	assertHTTP(t, f.post(created.URL, "", oldAuth), http.StatusNotFound, "WEBHOOK_NOT_FOUND")
	assertHTTP(t, f.post(rotated.URL, "", oldAuth), http.StatusUnauthorized, "WEBHOOK_UNAUTHORIZED")
	assertHTTP(t, f.post(rotated.URL, "", newAuth), http.StatusAccepted, "")

	deleted := decode[struct {
		ID      string
		Deleted bool
	}](t, execute(map[string]any{"action": "delete", "id": created.ID}))
	if !deleted.Deleted || deleted.ID != created.ID {
		t.Fatalf("delete = %+v", deleted)
	}
	assertHTTP(t, f.post(rotated.URL, "", newAuth), http.StatusNotFound, "WEBHOOK_NOT_FOUND")
	if turns := f.submitter.submitted(); len(turns) != 1 || turns[0].System.Kind != "webhook" {
		t.Fatalf("tool deletion should only confirm in turn, got %+v", turns)
	}
}

func TestDefaultWebhookOneShot(t *testing.T) {
	f := newFixture()
	issued := f.create(t, CreateInput{Name: "One shot"})
	hook := issued.Webhook
	if hook.MaxCalls != DefaultMaxCalls || hook.TimeoutSeconds != DefaultTimeoutSeconds {
		t.Fatalf("unexpected defaults: %+v", hook)
	}
	payload := `{"task":"<check>&" }`
	response := f.post(issued.URL, payload, http.Header{"Content-Type": {"application/json; charset=utf-8"}})
	assertHTTP(t, response, http.StatusAccepted, "")
	accepted := decode[struct {
		Accepted, Destroyed bool
		WebhookID, RunID    string
		CallCount, MaxCalls int64
	}](t, response.Body.String())
	if !accepted.Accepted || !accepted.Destroyed || accepted.WebhookID != hook.ID || accepted.RunID != "run-1" ||
		accepted.CallCount != 1 || accepted.MaxCalls != 1 {
		t.Fatalf("unexpected acceptance: %+v", accepted)
	}
	assertHTTP(t, f.post(issued.URL, payload, nil), http.StatusNotFound, "WEBHOOK_NOT_FOUND")
	turns := f.submitter.submitted()
	if len(turns) != 2 {
		t.Fatalf("got %d calls, want delivery and destruction", len(turns))
	}
	path := triggerPath(t, issued.URL)
	wantedSystem := run.SystemMessage{
		Kind: "webhook", Title: hook.Name, Source: "webhook", WebhookID: hook.ID, WebhookName: hook.Name,
		Method: http.MethodPost, Path: path[:len(hookPath)+8] + "...", ContentType: "application/json",
		CallCount: 1, MaxCalls: 1,
	}
	if turns[0].Text != payload || !reflect.DeepEqual(turns[0].System, wantedSystem) ||
		turns[0].Owner != f.agent.OwnerID || turns[0].Session != f.agent.SessionID ||
		!reflect.DeepEqual(turns[0].Options, f.agent.RunOptions()) {
		t.Fatalf("unexpected delivery: %+v", turns[0])
	}
	wrapped := run.FormatSystemMessageXML(&turns[0].System, turns[0].Text)
	if !strings.HasPrefix(wrapped, `<system-message type="webhook"`) ||
		!strings.Contains(wrapped, "&lt;check&gt;&amp;") || strings.Contains(wrapped, path) {
		t.Fatalf("unexpected system message: %s", wrapped)
	}
	hook.CallCount = 1
	assertDestroyed(t, f, turns[1], hook, "call_limit_reached")
}

func TestUnlimitedWebhookSurvivesSweep(t *testing.T) {
	f := newFixture()
	hook := f.create(t, CreateInput{Name: "Recurring", MaxCalls: new(int64(0)), TimeoutSeconds: new(int64(0))})
	if hook.Webhook.ExpiresAt != nil {
		t.Fatalf("webhook should never expire: %+v", hook.Webhook)
	}
	f.clock.Add(int64(24 * time.Hour))
	if count, err := f.service.SweepOnce(t.Context()); err != nil || count != 0 {
		t.Fatalf("sweep count = %d, err = %v", count, err)
	}
	for i := 1; i <= 3; i++ {
		response := f.post(hook.URL, "", nil)
		assertHTTP(t, response, http.StatusAccepted, "")
		accepted := decode[struct {
			Destroyed           bool
			CallCount, MaxCalls int
		}](t, response.Body.String())
		if accepted.Destroyed || accepted.CallCount != i || accepted.MaxCalls != 0 {
			t.Fatalf("unlimited webhook call %d: %+v", i, accepted)
		}
	}
	turns := f.submitter.submitted()
	if len(turns) != 3 {
		t.Fatalf("got %d system turns, want 3 deliveries", len(turns))
	}
	for _, turn := range turns {
		if turn.System.Kind != "webhook" || turn.Text != "(empty payload)" {
			t.Fatalf("unexpected turn: %+v", turn)
		}
	}
}

func TestExpiredWebhook(t *testing.T) {
	for _, mode := range []string{"sweep", "request"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture()
			issued := f.create(t, CreateInput{Name: "Expires", TimeoutSeconds: new(int64(60))})
			if issued.Webhook.ExpiresAt == nil || !issued.Webhook.ExpiresAt.Equal(f.service.now().Add(time.Minute)) {
				t.Fatalf("unexpected expiration: %v", issued.Webhook.ExpiresAt)
			}
			f.clock.Add(int64(time.Minute))
			if mode == "sweep" {
				if count, err := f.service.SweepOnce(t.Context()); err != nil || count != 1 {
					t.Fatalf("sweep count = %d, err = %v", count, err)
				}
			} else {
				assertHTTP(t, f.post(issued.URL, "", nil), http.StatusGone, "WEBHOOK_EXPIRED")
			}
			assertHTTP(t, f.post(issued.URL, "", nil), http.StatusNotFound, "WEBHOOK_NOT_FOUND")
			turns := f.submitter.submitted()
			if len(turns) != 1 {
				t.Fatalf("got %d turns, want one destruction notice", len(turns))
			}
			assertDestroyed(t, f, turns[0], issued.Webhook, "expired")
		})
	}
}

func TestUserDeletionNotifiesPinAgent(t *testing.T) {
	f := newFixture()
	issued := f.create(t, CreateInput{Name: "Removable"})
	if err := f.service.Delete(t.Context(), f.agent.OwnerID, f.agent.ID, issued.Webhook.ID, true); err != nil {
		t.Fatal(err)
	}
	assertHTTP(t, f.post(issued.URL, "", nil), http.StatusNotFound, "WEBHOOK_NOT_FOUND")
	turns := f.submitter.submitted()
	if len(turns) != 1 {
		t.Fatalf("got %d turns, want one destruction notice", len(turns))
	}
	assertDestroyed(t, f, turns[0], issued.Webhook, "deleted")
}

func assertDestroyed(t *testing.T, f *fixture, turn submittedTurn, hook pinagent.Webhook, reason string) {
	t.Helper()
	wanted := run.SystemMessage{
		Kind: "webhook-destroyed", Reason: reason, Title: hook.Name, Source: "webhook",
		WebhookID: hook.ID, WebhookName: hook.Name, CallCount: hook.CallCount, MaxCalls: hook.MaxCalls,
	}
	if !reflect.DeepEqual(turn.System, wanted) || !reflect.DeepEqual(turn.Options, f.agent.RunOptions()) ||
		turn.Owner != hook.OwnerID || turn.Session != f.agent.SessionID || !strings.Contains(turn.Text, "crontab") ||
		!strings.Contains(turn.Text, hook.ID) {
		t.Fatalf("unexpected destruction notice: %+v", turn)
	}
	wrapped := run.FormatSystemMessageXML(&turn.System, turn.Text)
	if !strings.HasPrefix(wrapped, `<system-message type="webhook-destroyed"`) ||
		!strings.Contains(wrapped, `reason="`+reason+`"`) {
		t.Fatalf("unexpected destruction system message: %s", wrapped)
	}
}

func TestWebhookValidationAndScope(t *testing.T) {
	f := newFixture()
	ctx := t.Context()
	owner, agent := f.agent.OwnerID, f.agent.ID
	for _, input := range []CreateInput{
		{Name: "   "}, {Name: strings.Repeat("界", MaxNameRunes+1)}, {Name: "bad mode", SecretMode: "other"},
		{Name: "bad limit", MaxCalls: new(int64(-1))}, {Name: "bad timeout", TimeoutSeconds: new(int64(-1))},
		{Name: "unencodable expiration", TimeoutSeconds: new(int64(8000 * 365 * 86400))},
	} {
		if _, err := f.service.Create(ctx, owner, agent, input); !errors.Is(err, pinagent.ErrInvalid) {
			t.Errorf("create invalid input %+v: %v", input, err)
		}
	}
	if _, err := f.service.Create(ctx, owner, "missing", CreateInput{Name: "test"}); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("create for missing agent: %v", err)
	}
	issued := f.create(t, CreateInput{Name: strings.Repeat("界", MaxNameRunes), MaxCalls: new(int64(0))})
	id := issued.Webhook.ID
	if _, err := f.service.Get(ctx, owner, "other agent", id); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("get for wrong agent: %v", err)
	}
	if _, err := f.service.Rotate(ctx, "other owner", agent, id); !errors.Is(err, pinagent.ErrNotFound) {
		t.Fatalf("rotate for wrong owner: %v", err)
	}
	assertHTTP(t, f.post(issued.URL, "", nil), http.StatusAccepted, "")
	for _, input := range []UpdateInput{
		{Name: new(" ")}, {MaxCalls: new(int64(1))}, {MaxCalls: new(int64(-1))}, {TimeoutSeconds: new(int64(-1))},
	} {
		if _, err := f.service.Update(ctx, owner, agent, id, input); !errors.Is(err, pinagent.ErrInvalid) {
			t.Errorf("update invalid input %+v: %v", input, err)
		}
	}
	f.clock.Add(int64(time.Minute))
	updated, err := f.service.Update(ctx, owner, agent, id, UpdateInput{TimeoutSeconds: new(int64(20)), MaxCalls: new(int64(2))})
	if err != nil || updated.CallCount != 1 || updated.MaxCalls != 2 || updated.ExpiresAt == nil ||
		!updated.ExpiresAt.Equal(f.service.now().Add(20*time.Second)) {
		t.Fatalf("update timeout and limit: %+v, %v", updated, err)
	}
}

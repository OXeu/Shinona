//go:build !nosqlite

package webhook

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/pinagent"
)

func TestRotatePreservesCredentialsWhenSecretWriteFails(t *testing.T) {
	dbtest.SkipUnlessSQLite(t, "inject a secret write failure with a SQLite trigger")
	ctx := t.Context()
	dsn := dbtest.EmptyDSN(t)
	db, err := sqlstore.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	const owner = "owner"
	identity := auth.Identity{Issuer: "https://fixture.example.test", Subject: owner, Email: "owner@example.test"}
	if _, err := db.Accounts.OAuthUser(ctx, identity, owner); err != nil {
		t.Fatal(err)
	}
	agent, err := db.PinAgents.CreatePinAgent(ctx, pinagent.Agent{ID: "agent", OwnerID: owner, SessionID: "session", Name: "Automation"})
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{Agents: db.PinAgents, Webhooks: db.PinAgents}
	issued, err := service.Create(ctx, owner, agent.ID, CreateInput{Name: "Signed", SecretMode: secretHMAC})
	if err != nil {
		t.Fatal(err)
	}

	fault, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fault.Close() })
	const failure = "fixture rejects webhook secret updates"
	if _, err := fault.ExecContext(ctx, `CREATE TRIGGER reject_webhook_secret_update
		BEFORE UPDATE OF secret ON pin_agent_webhooks
		WHEN NEW.secret <> OLD.secret
		BEGIN SELECT RAISE(ABORT, 'fixture rejects webhook secret updates'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Rotate(ctx, owner, agent.ID, issued.Webhook.ID); err == nil || !strings.Contains(err.Error(), failure) {
		t.Fatalf("Rotate returned %v, want the injected secret write failure", err)
	}

	persisted, err := service.Get(ctx, owner, agent.ID, issued.Webhook.ID)
	if err != nil {
		t.Fatal(err)
	}
	hashChanged := persisted.TokenHash != issued.Webhook.TokenHash
	secretChanged := persisted.Secret != issued.Secret
	if hashChanged || secretChanged {
		t.Fatalf("failed rotation changed persisted credentials: token hash changed = %t, signing secret changed = %t",
			hashChanged, secretChanged)
	}
}

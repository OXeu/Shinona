package sqlstore

import (
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/settings"
)

func TestDeleteAccountClearsOwnedRowsAndRejectsLateWrites(t *testing.T) {
	dbtest.SkipUnlessSQLite(t, "the fixture forces a failure with a SQLite trigger")
	ctx := t.Context()
	repo, err := Open(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := repo.Close(); err != nil {
			t.Error(err)
		}
	})
	now := time.Now().UTC()
	data := []byte("{}")
	db := repo.db.WithContext(ctx)
	const owner, admin = "target-account", "admin-account"
	for _, item := range []any{
		&userRow{ID: owner, Email: "user@example.test"},
		&userRow{ID: admin, Email: "admin@example.test", Admin: true},
		&projectRow{ID: "", OwnerID: owner, Name: ""},
		&projectRow{ID: "", OwnerID: admin, Name: ""},
		&projectRow{ID: "project", OwnerID: owner, Name: "Project"},
		&projectRow{ID: "other-project", OwnerID: admin, Name: "Project"},
		&sessionRow{ID: "chat", OwnerID: owner, ProjectID: "project", CreatedAt: now, UpdatedAt: now},
		&row{ID: "running-turn", OwnerID: owner, SessionID: "chat", Status: run.Running, CreatedAt: now, UpdatedAt: now},
		&runAttachmentRow{TurnID: "running-turn", Content: []byte("attachment")},
		&mcpGrantRow{OwnerID: owner, Server: "server", Grant: data},
		&e2bWorkspaceRow{OwnerID: owner, ProjectID: "project", Endpoint: "fixture", SandboxID: "box", Credentials: data},
		&sshServerRow{OwnerID: owner, ID: "fixture", Name: "Server", PrivateKey: "private"},
		&avatarRow{OwnerID: owner},
		&identityRow{OwnerID: owner, Issuer: "example", Subject: "subject"},
		&loginRow{OwnerID: owner, Key: "session-key", ExpiresAt: now.Add(time.Hour)},
	} {
		if err := db.Create(item).Error; err != nil {
			t.Fatalf("seed %T: %v", item, err)
		}
	}
	if err := repo.Settings.SetPolicy(ctx, owner, sandbox.Shared); err != nil {
		t.Fatal(err)
	}
	if err := repo.Settings.SaveComposerDefaults(ctx, owner, run.ComposerDefaults{Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Projects.SaveProjectSandboxConfig(ctx, owner, "project", run.ProjectSandboxConfig{Provider: "e2b"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Projects.SetWorkspaceRoot(ctx, owner, "chat", "project", "src"); err != nil {
		t.Fatal(err)
	}
	instance := settings.Values{settings.OAuthIssuer: "sender", settings.OAuthSecret: "mail-token"}
	if saved, err := repo.Settings.SaveSettingOverrides(ctx, 0, instance); err != nil || !saved {
		t.Fatalf("seed instance overrides: %t, %v", saved, err)
	}
	model := settings.Values{settings.ModelID: "fixture-model", settings.ModelAPIKey: "model-token"}
	if err := repo.Settings.SaveModelSettings(ctx, owner, model); err != nil {
		t.Fatal(err)
	}
	servers := settings.MCPConfig{{Name: "server", URL: "https://example.test/mcp", Token: "mcp-token"}}
	if err := repo.Settings.SaveMCPConfig(ctx, owner, servers, nil); err != nil {
		t.Fatal(err)
	}

	if err := db.Exec(`CREATE TRIGGER fail_delete BEFORE DELETE ON login_sessions
		BEGIN SELECT RAISE(ABORT, 'fixture failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.Accounts.DeleteAccount(ctx, admin, owner); err == nil {
		t.Fatal("expected deletion to roll back")
	}
	assertRows := func(expected int64) {
		t.Helper()
		for _, model := range []interface{ TableName() string }{
			&row{}, &sessionRow{}, &mcpServerRow{}, &mcpGrantRow{},
			&e2bWorkspaceRow{}, &sshServerRow{}, &avatarRow{},
			&identityRow{}, &loginRow{},
		} {
			var count int64
			err := db.Model(model).Where("owner_id = ?", owner).Count(&count).Error
			if err != nil || count != expected {
				t.Fatalf("%s has %d rows, expected %d: %v", model.TableName(), count, expected, err)
			}
		}
		for _, check := range []struct {
			query string
			want  int64
		}{
			{"SELECT count(*) FROM users WHERE id = 'target-account'", expected},
			{"SELECT count(*) FROM projects WHERE owner_id = 'target-account'", expected * 2},
			{"SELECT count(*) FROM run_attachments WHERE turn_id = 'running-turn'", expected},
			{"SELECT count(*) FROM session_list_revisions WHERE owner_id = 'target-account'", expected},
			{"SELECT count(*) FROM model_settings WHERE owner_id = 'target-account'", expected * 2},
		} {
			var count int64
			if err := db.Raw(check.query).Row().Scan(&count); err != nil || count != check.want {
				t.Fatalf("%s returned %d, expected %d: %v", check.query, count, check.want, err)
			}
		}
	}
	assertRows(1)
	if err := db.Exec("DROP TRIGGER fail_delete").Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.Accounts.DeleteAccount(ctx, admin, owner); err != nil {
		t.Fatal(err)
	}
	assertRows(0)
	if err := db.Take(&userRow{}, "id = ?", admin).Error; err != nil {
		t.Fatalf("unrelated user disappeared: %v", err)
	}
	if err := db.Take(&projectRow{}, "owner_id = ? AND id = ?", admin, "other-project").Error; err != nil {
		t.Fatalf("unrelated project disappeared: %v", err)
	}
	if stored, err := repo.Settings.SettingOverrides(ctx); err != nil || len(stored.Values) != 2 {
		t.Fatalf("account deletion changed the instance settings: %v", err)
	}
	if err := repo.Settings.SaveModelSettings(ctx, owner, model); err == nil {
		t.Fatal("late write recreated settings for a deleted account")
	}
	if err := repo.Settings.SaveMCPConfig(ctx, owner, servers, nil); err == nil {
		t.Fatal("late write recreated servers for a deleted account")
	}
	if err := db.Model(&projectRow{}).Where("owner_id = ? AND id = ?", admin, "other-project").UpdateColumn("owner_id", owner).Error; err == nil {
		t.Fatal("update assigned a project to a deleted account")
	}
	if _, err := repo.E2B.SaveE2BSandbox(ctx, owner, "project", "fixture", "", "new-box", data); err == nil {
		t.Fatal("late workspace creation resurrected a deleted account")
	}
}

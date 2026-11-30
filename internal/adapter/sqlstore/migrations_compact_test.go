package sqlstore

import (
	"errors"
	"maps"
	"reflect"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/dbtest"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/settings"
)

func TestCompactSchemaMigrationPreservesAllDataAcrossEngines(t *testing.T) {
	ctx := t.Context()
	dsn := dbtest.DSN(t)
	v2DB, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	resetToCompactV2Schema(t, v2DB.db)
	seedCompactV2Data(t, v2DB.db)
	installLegacyV2Triggers(t, v2DB.db)
	if err := v2DB.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("upgrade v2 -> v4: %v", err)
	}
	t.Cleanup(func() { _ = migrated.Close() })

	assertCompactLegacyDropped(t, migrated)
	assertCompactDataPreserved(t, migrated)

	if err := rerunCompactMigrationForTest(migrated.db); err != nil {
		t.Fatalf("re-run compact migration: %v", err)
	}
	assertCompactDataPreserved(t, migrated)

	for range 2 {
		if err := migrateStepRuntimeSchema(migrated.db, testSchemaDialect(migrated.db)); err != nil {
			t.Fatalf("re-run step runtime migration: %v", err)
		}
	}
	assertStepRuntimeSchema(t, migrated.db)

	reopened, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("reopen v4: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	assertCompactDataPreserved(t, reopened)
	assertCompactPostMigrationWrites(t, reopened)

	fresh, err := Open(ctx, dbtest.DSNNamed(t, "fresh"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fresh.Close() })
	assertMigratedSchemaMatchesFresh(t, migrated.db, fresh.db)
	if engineOf(migrated.db) == enginePostgres {
		assertPostgresStepRuntimeMatchesFresh(t, migrated.db, fresh.db)
	}
	assertCompactDeleteAccountCascades(t, reopened)
}

func seedCompactV2Data(t *testing.T, db *gorm.DB) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	userCol := testSchemaDialect(db).Quote("user")
	statements := []struct {
		sql  string
		args []any
	}{
		{"INSERT INTO users (id, email, name, avatar_url, avatar_version, admin, disabled) VALUES (?, ?, ?, ?, ?, ?, ?)",
			[]any{"alice", "alice@example.test", "Alice", "", "", true, false}},
		{"INSERT INTO users (id, email, name, avatar_url, avatar_version, admin, disabled) VALUES (?, ?, ?, ?, ?, ?, ?)",
			[]any{"bob", "bob@example.test", "Bob", "", "", false, false}},
		{"INSERT INTO users (id, email, name, avatar_url, avatar_version, admin, disabled) VALUES (?, ?, ?, ?, ?, ?, ?)",
			[]any{"carol", "carol@example.test", "Carol", "", "", false, false}},
		{"INSERT INTO oauth_identities (issuer, subject, owner_id) VALUES (?, ?, ?)",
			[]any{"https://idp.example.test", "sub-alice", "alice"}},
		{"INSERT INTO oauth_identities (issuer, subject, owner_id) VALUES (?, ?, ?)",
			[]any{"https://idp.example.test", "sub-carol", "carol"}},
		{"INSERT INTO instance_settings_revision (id, revision) VALUES (1, 7)", nil},
		{"INSERT INTO oidc_bootstrap (id, claimed) VALUES (1, ?)", []any{true}},
		{"INSERT INTO instance_setting_values (setting_key, value) VALUES (?, ?)",
			[]any{string(settings.OAuthIssuer), "https://idp.example.test"}},
		{"INSERT INTO instance_setting_secrets (setting_key, value) VALUES (?, ?)",
			[]any{string(settings.OAuthSecret), "top-secret-client"}},
		{"INSERT INTO model_setting_values (owner_id, setting_key, value) VALUES (?, ?, ?)",
			[]any{"alice", string(settings.ModelID), "gpt-5"}},
		{"INSERT INTO model_setting_secrets (owner_id, setting_key, value) VALUES (?, ?, ?)",
			[]any{"alice", string(settings.ModelAPIKey), "alice-model-key"}},
		{"INSERT INTO mcp_servers (owner_id, name, url, position, oauth_client_id) VALUES (?, ?, ?, ?, ?)",
			[]any{"alice", "docs", "https://docs.example.test/mcp", 0, "cid"}},
		{"INSERT INTO mcp_servers (owner_id, name, url, position, oauth_client_id) VALUES (?, ?, ?, ?, ?)",
			[]any{"alice", "tok", "https://tok.example.test/mcp", 1, nil}},
		{"INSERT INTO mcp_servers (owner_id, name, url, position, oauth_client_id) VALUES (?, ?, ?, ?, ?)",
			[]any{"alice", "plain", "https://plain.example.test/mcp", 2, nil}},
		{"INSERT INTO mcp_server_secrets (owner_id, name, bearer_token, client_secret) VALUES (?, ?, ?, ?)",
			[]any{"alice", "docs", "", "oauth-csecret"}},
		{"INSERT INTO mcp_server_secrets (owner_id, name, bearer_token, client_secret) VALUES (?, ?, ?, ?)",
			[]any{"alice", "tok", "mcp-bearer", ""}},
		{"INSERT INTO sandbox_settings (owner_id, policy) VALUES (?, ?)", []any{"alice", string(sandbox.Shared)}},
		{"INSERT INTO composer_defaults (owner_id, model, permission, thinking) VALUES (?, ?, ?, ?)",
			[]any{"alice", "gpt-5", "ask", "high"}},
		{"INSERT INTO composer_defaults (owner_id, model, permission, thinking) VALUES (?, ?, ?, ?)",
			[]any{"bob", "", "", ""}},
		{"INSERT INTO ssh_servers (owner_id, id, name, address, " + userCol +
			", host_fingerprint, template, private_key) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
			[]any{"alice", "ssh1", "DevBox", "10.0.0.10:22", "root", "SHA256:abc", "ubuntu", "priv"}},
		{"INSERT INTO projects (id, owner_id, name) VALUES (?, ?, ?)", []any{"proj-1", "alice", "Alpha"}},
		{"INSERT INTO projects (id, owner_id, name) VALUES (?, ?, ?)", []any{"proj-bob", "bob", "Alpha"}},
		{"INSERT INTO project_sandbox_settings (owner_id, project_id, ssh_server_id, provider, template," +
			" timeout_seconds, on_timeout) VALUES (?, ?, ?, ?, ?, ?, ?)",
			[]any{"alice", "", "ssh1", sandbox.ProviderSSH, "", 0, ""}},
		{"INSERT INTO project_sandbox_settings (owner_id, project_id, ssh_server_id, provider, template," +
			" timeout_seconds, on_timeout) VALUES (?, ?, ?, ?, ?, ?, ?)",
			[]any{"alice", "proj-1", nil, sandbox.ProviderE2B, "tpl-go", 180, sandbox.TimeoutKill}},
		{"INSERT INTO project_workspace_roots (owner_id, project_id, root) VALUES (?, ?, ?)",
			[]any{"alice", "", "default-ws"}},
		{"INSERT INTO project_workspace_roots (owner_id, project_id, root) VALUES (?, ?, ?)",
			[]any{"alice", "proj-1", "src/app"}},
		{"INSERT INTO agent_sessions (id, owner_id, project_id, title, turn_count, created_at, updated_at," +
			" pinned, custom_title, read_through) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
			[]any{"sess-default", "alice", "", "Default", 1, now, now, false, false, 0}},
		{"INSERT INTO agent_sessions (id, owner_id, project_id, title, turn_count, created_at, updated_at," +
			" pinned, custom_title, read_through) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
			[]any{"sess-proj", "alice", "proj-1", "Project", 2, now, now, false, false, 1}},
		{"INSERT INTO agent_sessions (id, owner_id, project_id, title, turn_count, created_at, updated_at," +
			" pinned, custom_title, read_through) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
			[]any{"sess-bob", "bob", "", "Bob", 0, now, now, false, false, 0}},
		{"INSERT INTO e2b_project_workspaces (owner_id, project_id, endpoint, sandbox_id, credentials) VALUES (?, ?, ?, ?, ?)",
			[]any{"alice", "", "ep", "sbx-def", []byte("cred-def")}},
		{"INSERT INTO e2b_project_workspaces (owner_id, project_id, endpoint, sandbox_id, credentials) VALUES (?, ?, ?, ?, ?)",
			[]any{"alice", "proj-1", "ep", "sbx-1", []byte("cred-1")}},
		{"INSERT INTO runs (id, owner_id, session_id, prompt, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
			[]any{"run-1", "alice", "sess-proj", "hi", string(run.Succeeded), now, now}},
		{"INSERT INTO session_list_revisions (owner_id, revision) VALUES (?, ?)", []any{"alice", 42}},
	}
	for _, stmt := range statements {
		if err := db.Exec(stmt.sql, stmt.args...).Error; err != nil {
			t.Fatalf("seed %s: %v", stmt.sql, err)
		}
	}
}

func assertCompactLegacyDropped(t *testing.T, repo *Database) {
	t.Helper()
	for _, table := range []string{
		"instance_settings_revision",
		"oidc_bootstrap",
		"instance_setting_values",
		"instance_setting_secrets",
		"model_setting_values",
		"model_setting_secrets",
		"mcp_server_secrets",
		"sandbox_settings",
		"composer_defaults",
		"project_sandbox_settings",
		"project_workspace_roots",
	} {
		if repo.db.Migrator().HasTable(table) {
			t.Errorf("legacy table survived compact migration: %s", table)
		}
	}
	for _, table := range []string{"agent_sessions", "e2b_project_workspaces"} {
		if repo.db.Migrator().HasColumn(table, "project_ref") {
			t.Errorf("legacy generated column remained: %s.project_ref", table)
		}
	}
}

func assertCompactDataPreserved(t *testing.T, repo *Database) {
	t.Helper()
	ctx := t.Context()

	overrides, err := repo.Settings.SettingOverrides(ctx)
	if err != nil {
		t.Fatalf("SettingOverrides: %v", err)
	}
	wantOverrides := settings.Values{settings.OAuthIssuer: "https://idp.example.test", settings.OAuthSecret: "top-secret-client"}
	if overrides.Revision != 7 || !maps.Equal(overrides.Values, wantOverrides) {
		t.Fatalf("SettingOverrides = %+v, want revision 7 & %+v", overrides, wantOverrides)
	}

	modelCfg, err := repo.Settings.ModelSettings(ctx, "alice")
	if err != nil {
		t.Fatalf("ModelSettings: %v", err)
	}
	wantModel := settings.Values{settings.ModelID: "gpt-5", settings.ModelAPIKey: "alice-model-key"}
	if !maps.Equal(modelCfg, wantModel) {
		t.Fatalf("ModelSettings = %+v, want %+v", modelCfg, wantModel)
	}

	mcpCfg, err := repo.Settings.MCPConfig(ctx, "alice")
	if err != nil {
		t.Fatalf("MCPConfig: %v", err)
	}
	wantMCP := settings.MCPConfig{
		{Name: "docs", URL: "https://docs.example.test/mcp",
			OAuth: &settings.MCPOAuthConfig{ClientID: "cid", ClientSecret: "oauth-csecret"}},
		{Name: "tok", URL: "https://tok.example.test/mcp", Token: "mcp-bearer"},
		{Name: "plain", URL: "https://plain.example.test/mcp"},
	}
	if !reflect.DeepEqual(mcpCfg, wantMCP) {
		t.Fatalf("MCPConfig = %+v, want %+v", mcpCfg, wantMCP)
	}

	if policy, err := repo.Settings.Policy(ctx, "alice"); err != nil || policy != sandbox.Shared {
		t.Fatalf("alice policy = %q, %v", policy, err)
	}
	if policy, err := repo.Settings.Policy(ctx, "bob"); err != nil || policy != "" {
		t.Fatalf("bob policy = %q, %v", policy, err)
	}

	if def, err := repo.Settings.ComposerDefaults(ctx, "alice"); err != nil ||
		!reflect.DeepEqual(def, &run.ComposerDefaults{Model: "gpt-5", Permission: "ask", Thinking: "high"}) {
		t.Fatalf("alice composer defaults = %+v, %v", def, err)
	}
	if def, err := repo.Settings.ComposerDefaults(ctx, "bob"); err != nil ||
		!reflect.DeepEqual(def, &run.ComposerDefaults{}) {
		t.Fatalf("bob composer defaults = %+v, %v", def, err)
	}
	if def, err := repo.Settings.ComposerDefaults(ctx, "carol"); err != nil || def != nil {
		t.Fatalf("carol composer defaults = %+v, %v", def, err)
	}

	projects, err := repo.Projects.Projects(ctx, "alice")
	if err != nil || len(projects) != 1 || projects[0].ID != "proj-1" || projects[0].Name != "Alpha" {
		t.Fatalf("alice Projects = %+v, %v", projects, err)
	}
	if _, err := repo.Projects.Project(ctx, "alice", ""); !errors.Is(err, run.ErrProject) {
		t.Fatalf("default Project('') error = %v, want ErrProject", err)
	}

	defCfg, err := repo.Projects.ProjectSandboxConfig(ctx, "alice", "")
	if err != nil || !reflect.DeepEqual(defCfg, &run.ProjectSandboxConfig{Provider: settings.SSHProviderName("ssh1")}) {
		t.Fatalf("alice default sandbox config = %+v, %v", defCfg, err)
	}
	projCfg, err := repo.Projects.ProjectSandboxConfig(ctx, "alice", "proj-1")
	wantProjCfg := &run.ProjectSandboxConfig{
		Provider:       sandbox.ProviderE2B,
		Template:       "tpl-go",
		TimeoutSeconds: 180,
		OnTimeout:      sandbox.TimeoutKill,
	}
	if err != nil || !reflect.DeepEqual(projCfg, wantProjCfg) {
		t.Fatalf("alice proj-1 sandbox config = %+v, %v", projCfg, err)
	}

	defWS, err := repo.Projects.WorkspaceSelection(ctx, "alice", "sess-default")
	if err != nil || defWS != (run.WorkspaceSelection{ProjectID: "", Root: "default-ws"}) {
		t.Fatalf("sess-default workspace = %+v, %v", defWS, err)
	}
	projWS, err := repo.Projects.WorkspaceSelection(ctx, "alice", "sess-proj")
	if err != nil || projWS != (run.WorkspaceSelection{ProjectID: "proj-1", Root: "src/app"}) {
		t.Fatalf("sess-proj workspace = %+v, %v", projWS, err)
	}

	if id, cred, err := repo.E2B.E2BSandbox(ctx, "alice", "", "ep"); err != nil || id != "sbx-def" || string(cred) != "cred-def" {
		t.Fatalf("E2B default = %q, %q, %v", id, string(cred), err)
	}
	if id, cred, err := repo.E2B.E2BSandbox(ctx, "alice", "proj-1", "ep"); err != nil || id != "sbx-1" || string(cred) != "cred-1" {
		t.Fatalf("E2B proj-1 = %q, %q, %v", id, string(cred), err)
	}
	if err := repo.Settings.RemoveSSHServer(ctx, "alice", "ssh1"); !errors.Is(err, settings.ErrSSHServerInUse) {
		t.Fatalf("RemoveSSHServer bound to default project: %v, want ErrSSHServerInUse", err)
	}
}

func assertCompactPostMigrationWrites(t *testing.T, repo *Database) {
	t.Helper()
	ctx := t.Context()
	identity := auth.Identity{Issuer: "https://idp.example.test", Subject: "sub-carol"}
	if err := repo.Accounts.SaveOAuthSession(ctx, "carol-sess", "carol", identity, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	carol, err := repo.Accounts.SessionUser(ctx, "carol-sess", time.Now())
	if err != nil || carol == nil || carol.Admin {
		t.Fatalf("oidc_claimed=true allowed non-admin carol to become admin: %+v, %v", carol, err)
	}
	if err := repo.Settings.SetPolicy(ctx, "bob", sandbox.Fresh); err != nil {
		t.Fatalf("SetPolicy post-migration: %v", err)
	}
	if policy, err := repo.Settings.Policy(ctx, "bob"); err != nil || policy != sandbox.Fresh {
		t.Fatalf("bob policy after update = %q, %v", policy, err)
	}
	if err := repo.Projects.SetWorkspaceRoot(ctx, "alice", "sess-default", "", "updated-ws"); err != nil {
		t.Fatalf("SetWorkspaceRoot default post-migration: %v", err)
	}
	revBefore, err := repo.Conversations.SessionListRevision(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Projects.RenameProject(ctx, "alice", "proj-1", "Beta"); err != nil {
		t.Fatalf("RenameProject post-migration: %v", err)
	}
	revAfter, err := repo.Conversations.SessionListRevision(ctx, "alice")
	if err != nil || revAfter <= revBefore {
		t.Fatalf("revision trigger did not fire post-migration: before=%d after=%d, %v", revBefore, revAfter, err)
	}
}

func assertCompactDeleteAccountCascades(t *testing.T, repo *Database) {
	t.Helper()
	ctx := t.Context()
	if err := repo.Accounts.SetAdmin(ctx, "bob", true); err != nil {
		t.Fatalf("promote bob for delete check: %v", err)
	}
	if err := repo.Accounts.DeleteAccount(ctx, "bob", "alice"); err != nil {
		t.Fatalf("DeleteAccount after compact migration: %v", err)
	}
	for _, query := range []string{
		"SELECT count(*) FROM users WHERE id = 'alice'",
		"SELECT count(*) FROM projects WHERE owner_id = 'alice'",
		"SELECT count(*) FROM agent_sessions WHERE owner_id = 'alice'",
		"SELECT count(*) FROM ssh_servers WHERE owner_id = 'alice'",
		"SELECT count(*) FROM e2b_project_workspaces WHERE owner_id = 'alice'",
	} {
		var count int64
		if err := repo.db.Raw(query).Row().Scan(&count); err != nil || count != 0 {
			t.Fatalf("%s = %d, want 0 (%v)", query, count, err)
		}
	}
}

func resetMySQLToV2(t *testing.T, db *gorm.DB) {
	t.Helper()
	var tables []string
	if err := db.Raw(`SELECT TABLE_NAME FROM information_schema.TABLES
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME <> 'schema_migrations'`).Scan(&tables).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("SET FOREIGN_KEY_CHECKS = 0").Error; err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		if err := db.Exec("DROP TABLE IF EXISTS `" + table + "`").Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec("SET FOREIGN_KEY_CHECKS = 1").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("DELETE FROM schema_migrations").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO schema_migrations (version, applied_at) VALUES (2, ?)", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
}

func resetPostgresToV2(t *testing.T, db *gorm.DB) {
	t.Helper()
	var tables []string
	if err := db.Raw(`SELECT tablename FROM pg_tables
		WHERE schemaname = 'public' AND tablename <> 'schema_migrations'`).Scan(&tables).Error; err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		if err := db.Exec(`DROP TABLE IF EXISTS "` + table + `" CASCADE`).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec("DELETE FROM schema_migrations").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO schema_migrations (version, applied_at) VALUES (2, ?)", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
}

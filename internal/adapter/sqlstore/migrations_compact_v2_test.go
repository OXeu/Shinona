package sqlstore

import (
	"testing"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

var legacyV2SchemaTables = []schema.Table{
	{
		Name: "account_avatars",
		Columns: []schema.Column{
			{Name: "owner_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "version", Kind: schema.KindText, Size: 191},
			{Name: "media_type", Kind: schema.KindText, Size: 191},
			{Name: "data", Kind: schema.KindBlob},
		},
		PrimaryKey:  []string{"owner_id"},
		ForeignKeys: []schema.ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "agent_sessions",
		Columns: []schema.Column{
			{Name: "id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "project_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "title", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "turn_count", Kind: schema.KindInteger, NotNull: true},
			{Name: "created_at", Kind: schema.KindTime, NotNull: true},
			{Name: "updated_at", Kind: schema.KindTime, NotNull: true},
			{Name: "pinned", Kind: schema.KindBool, NotNull: true},
			{Name: "custom_title", Kind: schema.KindBool, NotNull: true},
			{Name: "read_through", Kind: schema.KindInteger, NotNull: true},
			{Name: "archived_at", Kind: schema.KindTime},
			{Name: "project_ref", Kind: schema.KindText, Size: 191, Generated: "NULLIF(project_id, '')"},
		},
		PrimaryKey: []string{"id"},
		Uniques:    [][]string{{"owner_id", "id"}},
		Indexes: [][]string{
			{"owner_id", "project_id", "pinned", "updated_at", "id"},
			{"owner_id", "pinned", "updated_at", "id"},
			{"owner_id", "project_ref"},
		},
		ForeignKeys: []schema.ForeignKey{
			{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"},
			{Columns: []string{"owner_id", "project_ref"}, Table: "projects", RefColumns: []string{"owner_id", "id"}},
		},
	},
	{
		Name: "composer_defaults",
		Columns: []schema.Column{
			{Name: "owner_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "model", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "permission", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "thinking", Kind: schema.KindText, Size: 191, NotNull: true},
		},
		PrimaryKey:  []string{"owner_id"},
		ForeignKeys: []schema.ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "e2b_project_workspaces",
		Columns: []schema.Column{
			{Name: "owner_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "project_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "endpoint", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "sandbox_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "credentials", Kind: schema.KindBlob, NotNull: true},
			{Name: "project_ref", Kind: schema.KindText, Size: 191, Generated: "NULLIF(project_id, '')"},
		},
		PrimaryKey: []string{"owner_id", "project_id", "endpoint"},
		Indexes:    [][]string{{"owner_id", "project_ref"}},
		ForeignKeys: []schema.ForeignKey{
			{Columns: []string{"owner_id", "project_ref"}, Table: "projects", RefColumns: []string{"owner_id", "id"}, OnDelete: "CASCADE"},
			{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"},
		},
	},
	{
		Name: "instance_settings_revision",
		Columns: []schema.Column{
			{Name: "id", Kind: schema.KindInteger, NotNull: true},
			{Name: "revision", Kind: schema.KindInteger, NotNull: true},
		},
		PrimaryKey: []string{"id"},
	},
	{
		Name: "instance_setting_secrets",
		Columns: []schema.Column{
			{Name: "setting_key", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "value", Kind: schema.KindLongText, NotNull: true},
		},
		PrimaryKey: []string{"setting_key"},
	},
	{
		Name: "instance_setting_values",
		Columns: []schema.Column{
			{Name: "setting_key", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "value", Kind: schema.KindLongText, NotNull: true},
		},
		PrimaryKey: []string{"setting_key"},
	},
	{
		Name: "login_sessions",
		Columns: []schema.Column{
			{Name: "session_key", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "expires_at", Kind: schema.KindTime, NotNull: true},
		},
		PrimaryKey:  []string{"session_key"},
		Indexes:     [][]string{{"expires_at"}, {"owner_id"}},
		ForeignKeys: []schema.ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "mcp_oauth_grants",
		Columns: []schema.Column{
			{Name: "owner_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "server", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "grant_value", Kind: schema.KindBlob, NotNull: true},
		},
		PrimaryKey:  []string{"owner_id", "server"},
		ForeignKeys: []schema.ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "mcp_servers",
		Columns: []schema.Column{
			{Name: "owner_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "name", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "url", Kind: schema.KindLongText, NotNull: true},
			{Name: "position", Kind: schema.KindInteger, NotNull: true},
			{Name: "oauth_client_id", Kind: schema.KindText, Size: 191},
		},
		PrimaryKey:  []string{"owner_id", "name"},
		Uniques:     [][]string{{"owner_id", "position"}},
		ForeignKeys: []schema.ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "mcp_server_secrets",
		Columns: []schema.Column{
			{Name: "owner_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "name", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "bearer_token", Kind: schema.KindLongText, NotNull: true},
			{Name: "client_secret", Kind: schema.KindLongText, NotNull: true},
		},
		PrimaryKey: []string{"owner_id", "name"},
		ForeignKeys: []schema.ForeignKey{{
			Columns: []string{"owner_id", "name"}, Table: "mcp_servers", RefColumns: []string{"owner_id", "name"}, OnDelete: "CASCADE",
		}},
	},
	{
		Name: "model_setting_secrets",
		Columns: []schema.Column{
			{Name: "owner_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "setting_key", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "value", Kind: schema.KindLongText, NotNull: true},
		},
		PrimaryKey:  []string{"owner_id", "setting_key"},
		ForeignKeys: []schema.ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "model_setting_values",
		Columns: []schema.Column{
			{Name: "owner_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "setting_key", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "value", Kind: schema.KindLongText, NotNull: true},
		},
		PrimaryKey:  []string{"owner_id", "setting_key"},
		ForeignKeys: []schema.ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "oauth_flows",
		Columns: []schema.Column{
			{Name: "flow_key", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "nonce", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "verifier", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "expires_at", Kind: schema.KindTime, NotNull: true},
			{Name: "version", Kind: schema.KindText, Size: 191},
		},
		PrimaryKey: []string{"flow_key"},
		Indexes:    [][]string{{"expires_at"}},
	},
	{
		Name: "oauth_identities",
		Columns: []schema.Column{
			{Name: "issuer", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "subject", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: schema.KindText, Size: 191, NotNull: true},
		},
		PrimaryKey:  []string{"issuer", "subject"},
		Indexes:     [][]string{{"owner_id"}},
		ForeignKeys: []schema.ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "oidc_bootstrap",
		Columns: []schema.Column{
			{Name: "id", Kind: schema.KindInteger, NotNull: true},
			{Name: "claimed", Kind: schema.KindBool, NotNull: true},
		},
		PrimaryKey: []string{"id"},
	},
	{
		Name: "projects",
		Columns: []schema.Column{
			{Name: "id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "name", Kind: schema.KindText, Size: 191, NotNull: true},
		},
		PrimaryKey:  []string{"id"},
		Uniques:     [][]string{{"owner_id", "id"}, {"owner_id", "name"}},
		ForeignKeys: []schema.ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "project_sandbox_settings",
		Columns: []schema.Column{
			{Name: "owner_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "project_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "ssh_server_id", Kind: schema.KindText, Size: 191},
			{Name: "provider", Kind: schema.KindText, Size: 191},
			{Name: "template", Kind: schema.KindText, Size: 191},
			{Name: "timeout_seconds", Kind: schema.KindInteger},
			{Name: "on_timeout", Kind: schema.KindText, Size: 191},
			{Name: "project_ref", Kind: schema.KindText, Size: 191, Generated: "NULLIF(project_id, '')"},
		},
		PrimaryKey: []string{"owner_id", "project_id"},
		Indexes:    [][]string{{"owner_id", "project_ref"}, {"owner_id", "ssh_server_id"}},
		ForeignKeys: []schema.ForeignKey{
			{Columns: []string{"owner_id", "project_ref"}, Table: "projects", RefColumns: []string{"owner_id", "id"}, OnDelete: "CASCADE"},
			{Columns: []string{"owner_id", "ssh_server_id"}, Table: "ssh_servers", RefColumns: []string{"owner_id", "id"}},
			{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"},
		},
	},
	{
		Name: "project_workspace_roots",
		Columns: []schema.Column{
			{Name: "owner_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "project_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "root", Kind: schema.KindLongText, NotNull: true},
			{Name: "project_ref", Kind: schema.KindText, Size: 191, Generated: "NULLIF(project_id, '')"},
		},
		PrimaryKey: []string{"owner_id", "project_id"},
		Indexes:    [][]string{{"owner_id", "project_ref"}},
		ForeignKeys: []schema.ForeignKey{
			{Columns: []string{"owner_id", "project_ref"}, Table: "projects", RefColumns: []string{"owner_id", "id"}, OnDelete: "CASCADE"},
			{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"},
		},
	},
	{
		Name: "runs",
		Columns: []schema.Column{
			{Name: "id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: schema.KindText, Size: 191},
			{Name: "session_id", Kind: schema.KindText, Size: 191},
			{Name: "retry_of", Kind: schema.KindText, Size: 191},
			{Name: "sequence", Kind: schema.KindInteger},
			{Name: "policy", Kind: schema.KindText, Size: 191},
			{Name: "backend", Kind: schema.KindText, Size: 191},
			{Name: "prompt", Kind: schema.KindLongText, NotNull: true},
			{Name: "payload", Kind: schema.KindLongText},
			{Name: "steering", Kind: schema.KindLongText},
			{Name: "parts", Kind: schema.KindLongText},
			{Name: "agent_messages", Kind: schema.KindBlob},
			{Name: "compacted_context", Kind: schema.KindBlob},
			{Name: "context_tokens", Kind: schema.KindInteger},
			{Name: "context_window", Kind: schema.KindInteger},
			{Name: "token_usage", Kind: schema.KindLongText},
			{Name: "status", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "output", Kind: schema.KindLongText},
			{Name: "created_at", Kind: schema.KindTime, NotNull: true},
			{Name: "started_at", Kind: schema.KindTime},
			{Name: "updated_at", Kind: schema.KindTime, NotNull: true},
			{Name: "reverted_at", Kind: schema.KindTime},
		},
		PrimaryKey: []string{"id"},
		Indexes: [][]string{
			{"status", "created_at"},
			{"session_id", "sequence"},
			{"session_id", "status", "sequence"},
			{"session_id", "owner_id", "sequence", "id"},
			{"owner_id", "session_id"},
		},
		ForeignKeys: []schema.ForeignKey{{
			Columns: []string{"owner_id", "session_id"}, Table: "agent_sessions", RefColumns: []string{"owner_id", "id"}, OnDelete: "CASCADE",
		}},
	},
	{
		Name: "run_attachments",
		Columns: []schema.Column{
			{Name: "turn_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "position", Kind: schema.KindInteger, NotNull: true},
			{Name: "content", Kind: schema.KindBlob, NotNull: true},
		},
		PrimaryKey:  []string{"turn_id", "position"},
		ForeignKeys: []schema.ForeignKey{{Columns: []string{"turn_id"}, Table: "runs", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "sandbox_settings",
		Columns: []schema.Column{
			{Name: "owner_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "policy", Kind: schema.KindText, Size: 191, NotNull: true},
		},
		PrimaryKey:  []string{"owner_id"},
		ForeignKeys: []schema.ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "session_list_revisions",
		Columns: []schema.Column{
			{Name: "owner_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "revision", Kind: schema.KindInteger, NotNull: true},
		},
		PrimaryKey:  []string{"owner_id"},
		ForeignKeys: []schema.ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "ssh_servers",
		Columns: []schema.Column{
			{Name: "owner_id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "name", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "address", Kind: schema.KindText, Size: 191},
			{Name: "user", Kind: schema.KindText, Size: 191},
			{Name: "host_fingerprint", Kind: schema.KindText, Size: 191},
			{Name: "template", Kind: schema.KindText, Size: 191},
			{Name: "private_key", Kind: schema.KindLongText},
		},
		PrimaryKey:  []string{"owner_id", "id"},
		Uniques:     [][]string{{"owner_id", "name"}},
		ForeignKeys: []schema.ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "users",
		Columns: []schema.Column{
			{Name: "id", Kind: schema.KindText, Size: 191, NotNull: true},
			{Name: "email", Kind: schema.KindLongText, NotNull: true},
			{Name: "name", Kind: schema.KindText, Size: 191},
			{Name: "avatar_url", Kind: schema.KindLongText},
			{Name: "avatar_version", Kind: schema.KindText, Size: 191},
			{Name: "admin", Kind: schema.KindBool},
			{Name: "disabled", Kind: schema.KindBool, NotNull: true},
		},
		PrimaryKey: []string{"id"},
	},
}

func resetToCompactV2Schema(t *testing.T, db *gorm.DB) {
	t.Helper()
	switch engineOf(db) {
	case engineSQLite:
		resetSQLiteToV2(t, db)
	case engineMySQL:
		resetMySQLToV2(t, db)
	case enginePostgres:
		resetPostgresToV2(t, db)
	default:
		t.Fatalf("unsupported engine %s", engineOf(db))
	}
	for _, statement := range schema.Render(legacyV2SchemaTables, testSchemaDialect(db)) {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatalf("render v2 schema: %v: %s", err, statement)
		}
	}
}

func installLegacyV2Triggers(t *testing.T, db *gorm.DB) {
	t.Helper()
	switch engineOf(db) {
	case engineSQLite:
		if err := installSQLiteRevisionTriggersForTest(db); err != nil {
			t.Fatal(err)
		}
	case engineMySQL:
		if err := installMySQLRevisionTriggers(db); err != nil {
			t.Fatal(err)
		}
	case enginePostgres:
		if err := installPostgresRevisionTriggers(db); err != nil {
			t.Fatal(err)
		}
	}
}

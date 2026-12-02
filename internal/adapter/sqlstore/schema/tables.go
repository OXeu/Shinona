package schema

import "slices"

var RunStepColumns = []Column{
	{Name: "step_index", Kind: KindInteger},
	{Name: "lease_owner", Kind: KindText, Size: 191},
	{Name: "lease_expires_at", Kind: KindTime},
	{Name: "stop_requested_at", Kind: KindTime},
	{Name: "live_revision", Kind: KindInteger},
	{Name: "live_context", Kind: KindLongText},
}

var RunCheckpointColumns = []Column{
	{Name: "checkpoint_parts", Kind: KindLongText},
}

// Persist the byte count so readers do not have to fetch off-page turn data.
var RunStoredBytes = Column{Name: "stored_bytes", Kind: KindInteger, Stored: true,
	Generated: `CAST(0 AS DECIMAL(20,0)) + COALESCE(OCTET_LENGTH(prompt), 0) + COALESCE(OCTET_LENGTH(output), 0)
		+ COALESCE(OCTET_LENGTH(parts), 0) + COALESCE(OCTET_LENGTH(steering), 0) + COALESCE(OCTET_LENGTH(payload), 0)
		+ COALESCE(OCTET_LENGTH(token_usage), 0) + COALESCE(OCTET_LENGTH(live_context), 0)`,
}

var RunLeaseIndex = []string{"status", "lease_expires_at"}

var Tables = slices.Concat([]Table{
	{
		Name: "account_avatars",
		Columns: []Column{
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "version", Kind: KindText, Size: 191},
			{Name: "media_type", Kind: KindText, Size: 191},
			{Name: "data", Kind: KindBlob},
		},
		PrimaryKey:  []string{"owner_id"},
		ForeignKeys: []ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "agent_sessions",
		Columns: []Column{
			{Name: "id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "project_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "title", Kind: KindText, Size: 191, NotNull: true},
			{Name: "turn_count", Kind: KindInteger, NotNull: true},
			{Name: "created_at", Kind: KindTime, NotNull: true},
			{Name: "updated_at", Kind: KindTime, NotNull: true},
			{Name: "pinned", Kind: KindBool, NotNull: true},
			{Name: "custom_title", Kind: KindBool, NotNull: true},
			{Name: "read_through", Kind: KindInteger, NotNull: true},
			{Name: "archived_at", Kind: KindTime},
		},
		PrimaryKey: []string{"id"},
		Uniques:    [][]string{{"owner_id", "id"}},
		Indexes:    [][]string{{"owner_id", "project_id", "pinned", "updated_at", "id"}, {"owner_id", "pinned", "updated_at", "id"}},
		ForeignKeys: []ForeignKey{
			{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"},
			{Columns: []string{"owner_id", "project_id"}, Table: "projects", RefColumns: []string{"owner_id", "id"}},
		},
	},
	{
		Name: "e2b_project_workspaces",
		Columns: []Column{
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "project_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "endpoint", Kind: KindText, Size: 191, NotNull: true},
			{Name: "sandbox_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "credentials", Kind: KindBlob, NotNull: true},
		},
		PrimaryKey: []string{"owner_id", "project_id", "endpoint"},
		ForeignKeys: []ForeignKey{
			{Columns: []string{"owner_id", "project_id"}, Table: "projects", RefColumns: []string{"owner_id", "id"}, OnDelete: "CASCADE"},
			{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"},
		},
	},
	{
		Name: "instance_settings",
		Columns: []Column{
			{Name: "setting_key", Kind: KindText, Size: 191, NotNull: true},
			{Name: "value", Kind: KindLongText, NotNull: true},
		},
		PrimaryKey: []string{"setting_key"},
	},
	{
		Name: "instance_state",
		Columns: []Column{
			{Name: "id", Kind: KindInteger, NotNull: true},
			{Name: "settings_revision", Kind: KindInteger, NotNull: true},
			{Name: "oidc_claimed", Kind: KindBool, NotNull: true},
		},
		PrimaryKey: []string{"id"},
	},
	{
		Name: "login_sessions",
		Columns: []Column{
			{Name: "session_key", Kind: KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "expires_at", Kind: KindTime, NotNull: true},
		},
		PrimaryKey:  []string{"session_key"},
		Indexes:     [][]string{{"expires_at"}, {"owner_id"}},
		ForeignKeys: []ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "mcp_oauth_grants",
		Columns: []Column{
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "server", Kind: KindText, Size: 191, NotNull: true},
			{Name: "grant_value", Kind: KindBlob, NotNull: true},
		},
		PrimaryKey:  []string{"owner_id", "server"},
		ForeignKeys: []ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "mcp_servers",
		Columns: []Column{
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "name", Kind: KindText, Size: 191, NotNull: true},
			{Name: "url", Kind: KindLongText, NotNull: true},
			{Name: "position", Kind: KindInteger, NotNull: true},
			{Name: "oauth_client_id", Kind: KindText, Size: 191},
			{Name: "bearer_token", Kind: KindLongText},
			{Name: "client_secret", Kind: KindLongText},
		},
		PrimaryKey:  []string{"owner_id", "name"},
		Uniques:     [][]string{{"owner_id", "position"}},
		ForeignKeys: []ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "model_settings",
		Columns: []Column{
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "setting_key", Kind: KindText, Size: 191, NotNull: true},
			{Name: "value", Kind: KindLongText, NotNull: true},
		},
		PrimaryKey:  []string{"owner_id", "setting_key"},
		ForeignKeys: []ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "oauth_flows",
		Columns: []Column{
			{Name: "flow_key", Kind: KindText, Size: 191, NotNull: true},
			{Name: "nonce", Kind: KindText, Size: 191, NotNull: true},
			{Name: "verifier", Kind: KindText, Size: 191, NotNull: true},
			{Name: "expires_at", Kind: KindTime, NotNull: true},
			{Name: "version", Kind: KindText, Size: 191},
		},
		PrimaryKey: []string{"flow_key"},
		Indexes:    [][]string{{"expires_at"}},
	},
	{
		Name: "oauth_identities",
		Columns: []Column{
			{Name: "issuer", Kind: KindText, Size: 191, NotNull: true},
			{Name: "subject", Kind: KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
		},
		PrimaryKey:  []string{"issuer", "subject"},
		Indexes:     [][]string{{"owner_id"}},
		ForeignKeys: []ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "project_locks",
		Columns: []Column{
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "project_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "lock_owner", Kind: KindText, Size: 191, NotNull: true},
			{Name: "expires_at", Kind: KindTime, NotNull: true},
		},
		PrimaryKey:  []string{"owner_id", "project_id"},
		ForeignKeys: []ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "projects",
		Columns: []Column{
			{Name: "id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "name", Kind: KindText, Size: 191, NotNull: true},
			{Name: "ssh_server_id", Kind: KindText, Size: 191},
			{Name: "sandbox_provider", Kind: KindText, Size: 191},
			{Name: "sandbox_template", Kind: KindText, Size: 191},
			{Name: "sandbox_timeout_seconds", Kind: KindInteger},
			{Name: "sandbox_on_timeout", Kind: KindText, Size: 191},
			{Name: "workspace_root", Kind: KindLongText},
		},
		PrimaryKey: []string{"owner_id", "id"},
		Uniques:    [][]string{{"owner_id", "name"}},
		Indexes:    [][]string{{"owner_id", "ssh_server_id"}},
		ForeignKeys: []ForeignKey{
			{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"},
			{Columns: []string{"owner_id", "ssh_server_id"}, Table: "ssh_servers", RefColumns: []string{"owner_id", "id"}},
		},
	},
	{
		Name: "runs",
		Columns: append(append([]Column{
			{Name: "id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: KindText, Size: 191},
			{Name: "session_id", Kind: KindText, Size: 191},
			{Name: "retry_of", Kind: KindText, Size: 191},
			{Name: "sequence", Kind: KindInteger},
			{Name: "policy", Kind: KindText, Size: 191},
			{Name: "backend", Kind: KindText, Size: 191},
			{Name: "prompt", Kind: KindLongText, NotNull: true},
			{Name: "payload", Kind: KindLongText},
			{Name: "steering", Kind: KindLongText},
			{Name: "parts", Kind: KindLongText},
			{Name: "agent_messages", Kind: KindBlob},
			{Name: "compacted_context", Kind: KindBlob},
			{Name: "context_tokens", Kind: KindInteger},
			{Name: "context_window", Kind: KindInteger},
			{Name: "token_usage", Kind: KindLongText},
			{Name: "status", Kind: KindText, Size: 191, NotNull: true},
			{Name: "output", Kind: KindLongText},
			{Name: "created_at", Kind: KindTime, NotNull: true},
			{Name: "started_at", Kind: KindTime},
			{Name: "updated_at", Kind: KindTime, NotNull: true},
			{Name: "reverted_at", Kind: KindTime},
			RunStoredBytes,
		}, RunStepColumns...), RunCheckpointColumns...),
		PrimaryKey: []string{"id"},
		Indexes: [][]string{
			{"status", "created_at"}, {"session_id", "sequence"}, {"session_id", "status", "sequence"},
			{"session_id", "owner_id", "sequence", "id"}, {"owner_id", "session_id"}, RunLeaseIndex,
		},
		ForeignKeys: []ForeignKey{
			{Columns: []string{"owner_id", "session_id"}, Table: "agent_sessions", RefColumns: []string{"owner_id", "id"}, OnDelete: "CASCADE"},
		},
	},
	{
		Name: "run_attachments",
		Columns: []Column{
			{Name: "turn_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "position", Kind: KindInteger, NotNull: true},
			{Name: "content", Kind: KindBlob, NotNull: true},
		},
		PrimaryKey:  []string{"turn_id", "position"},
		ForeignKeys: []ForeignKey{{Columns: []string{"turn_id"}, Table: "runs", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "run_steering_messages",
		Columns: []Column{
			{Name: "id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "run_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "session_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "sequence", Kind: KindInteger, NotNull: true},
			{Name: "text", Kind: KindLongText, NotNull: true},
			{Name: "delivered", Kind: KindBool, NotNull: true},
			{Name: "created_at", Kind: KindTime, NotNull: true},
		},
		PrimaryKey:  []string{"id"},
		Indexes:     [][]string{{"run_id", "sequence"}, {"run_id", "delivered", "sequence"}},
		ForeignKeys: []ForeignKey{{Columns: []string{"run_id"}, Table: "runs", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "session_list_revisions",
		Columns: []Column{
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "revision", Kind: KindInteger, NotNull: true},
		},
		PrimaryKey:  []string{"owner_id"},
		ForeignKeys: []ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "ssh_servers",
		Columns: []Column{
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "name", Kind: KindText, Size: 191, NotNull: true},
			{Name: "address", Kind: KindText, Size: 191},
			{Name: "user", Kind: KindText, Size: 191},
			{Name: "host_fingerprint", Kind: KindText, Size: 191},
			{Name: "template", Kind: KindText, Size: 191},
			{Name: "private_key", Kind: KindLongText},
		},
		PrimaryKey:  []string{"owner_id", "id"},
		Uniques:     [][]string{{"owner_id", "name"}},
		ForeignKeys: []ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "users",
		Columns: []Column{
			{Name: "id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "email", Kind: KindLongText, NotNull: true},
			{Name: "name", Kind: KindText, Size: 191},
			{Name: "avatar_url", Kind: KindLongText},
			{Name: "avatar_version", Kind: KindText, Size: 191},
			{Name: "admin", Kind: KindBool},
			{Name: "disabled", Kind: KindBool, NotNull: true},
			{Name: "sandbox_policy", Kind: KindText, Size: 191},
			{Name: "composer_model", Kind: KindText, Size: 191},
			{Name: "composer_permission", Kind: KindText, Size: 191},
			{Name: "composer_thinking", Kind: KindText, Size: 191},
		},
		PrimaryKey: []string{"id"},
	},
}, PinAgentTables, PinAgentTargetTables, AutomationTables, ArtifactTables, SnapshotTables, ChatOpsTables)

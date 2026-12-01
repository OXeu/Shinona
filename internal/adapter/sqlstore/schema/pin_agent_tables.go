package schema

// PinAgentTables is shared by the fresh schema and the version 7 migrations.
var PinAgentTables = []Table{
	{
		Name: "pin_agents",
		Columns: []Column{
			{Name: "id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "session_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "name", Kind: KindText, Size: 191, NotNull: true},
			{Name: "description", Kind: KindLongText, NotNull: true},
			{Name: "system_prompt", Kind: KindLongText, NotNull: true},
			{Name: "model", Kind: KindLongText, NotNull: true},
			{Name: "thinking", Kind: KindText, Size: 191, NotNull: true},
			{Name: "enabled_tools", Kind: KindLongText, NotNull: true},
			{Name: "enabled_plugins", Kind: KindLongText, NotNull: true},
			{Name: "mcp_servers", Kind: KindLongText, NotNull: true},
			{Name: "a2a_token_hash", Kind: KindText, Size: 191, NotNull: true},
			{Name: "created_at", Kind: KindTime, NotNull: true},
			{Name: "updated_at", Kind: KindTime, NotNull: true},
		},
		PrimaryKey: []string{"id"},
		Uniques:    [][]string{{"owner_id", "id"}, {"session_id"}},
		Indexes:    [][]string{{"owner_id", "updated_at", "id"}, {"a2a_token_hash"}},
		ForeignKeys: []ForeignKey{
			{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"},
			{Columns: []string{"owner_id", "session_id"}, Table: "agent_sessions", RefColumns: []string{"owner_id", "id"}, OnDelete: "CASCADE"},
		},
	},
	{
		Name: "pin_agent_a2a_peers",
		Columns: []Column{
			{Name: "id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "name", Kind: KindText, Size: 191, NotNull: true},
			{Name: "description", Kind: KindLongText, NotNull: true},
			{Name: "card_url", Kind: KindLongText, NotNull: true},
			{Name: "endpoint", Kind: KindLongText, NotNull: true},
			{Name: "auth_token", Kind: KindLongText, NotNull: true},
			{Name: "enabled", Kind: KindBool, NotNull: true},
			{Name: "last_error", Kind: KindLongText, NotNull: true},
			{Name: "created_at", Kind: KindTime, NotNull: true},
			{Name: "updated_at", Kind: KindTime, NotNull: true},
		},
		PrimaryKey:  []string{"id"},
		Indexes:     [][]string{{"owner_id", "created_at", "id"}},
		ForeignKeys: []ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
	{
		Name: "pin_agent_a2a_tasks",
		Columns: []Column{
			{Name: "id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "pin_agent_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "direction", Kind: KindText, Size: 191, NotNull: true},
			{Name: "target_kind", Kind: KindText, Size: 191, NotNull: true},
			{Name: "target_id", Kind: KindLongText, NotNull: true},
			{Name: "target_name", Kind: KindLongText, NotNull: true},
			{Name: "remote_task_id", Kind: KindLongText, NotNull: true},
			{Name: "run_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "state", Kind: KindText, Size: 191, NotNull: true},
			{Name: "request_text", Kind: KindLongText, NotNull: true},
			{Name: "reply_text", Kind: KindLongText, NotNull: true},
			{Name: "error_text", Kind: KindLongText, NotNull: true},
			{Name: "created_at", Kind: KindTime, NotNull: true},
			{Name: "updated_at", Kind: KindTime, NotNull: true},
		},
		PrimaryKey: []string{"id"},
		Indexes:    [][]string{{"owner_id", "pin_agent_id", "created_at"}, {"pin_agent_id", "run_id"}},
		ForeignKeys: []ForeignKey{
			{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"},
			{Columns: []string{"owner_id", "pin_agent_id"}, Table: "pin_agents", RefColumns: []string{"owner_id", "id"}, OnDelete: "CASCADE"},
		},
	},
	{
		Name: "pin_agent_webhooks",
		Columns: []Column{
			{Name: "id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "pin_agent_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "name", Kind: KindText, Size: 191, NotNull: true},
			{Name: "token_hash", Kind: KindText, Size: 191, NotNull: true},
			{Name: "secret_mode", Kind: KindText, Size: 191, NotNull: true},
			{Name: "secret", Kind: KindLongText, NotNull: true},
			{Name: "timeout_seconds", Kind: KindInteger, NotNull: true},
			{Name: "expires_at", Kind: KindTime},
			{Name: "max_calls", Kind: KindInteger, NotNull: true},
			{Name: "call_count", Kind: KindInteger, NotNull: true},
			{Name: "last_triggered_at", Kind: KindTime},
			{Name: "created_at", Kind: KindTime, NotNull: true},
			{Name: "updated_at", Kind: KindTime, NotNull: true},
		},
		PrimaryKey: []string{"id"},
		Uniques:    [][]string{{"token_hash"}},
		Indexes:    [][]string{{"owner_id", "pin_agent_id", "created_at"}, {"expires_at"}},
		ForeignKeys: []ForeignKey{
			{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"},
			{Columns: []string{"owner_id", "pin_agent_id"}, Table: "pin_agents", RefColumns: []string{"owner_id", "id"}, OnDelete: "CASCADE"},
		},
	},
}

var PinAgentA2ATargetTable = Table{
	Name: "pin_agent_a2a_targets",
	Columns: []Column{
		{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
		{Name: "source_agent_id", Kind: KindText, Size: 191, NotNull: true},
		{Name: "target_agent_id", Kind: KindText, Size: 191, NotNull: true},
		{Name: "created_at", Kind: KindTime, NotNull: true},
	},
	PrimaryKey: []string{"owner_id", "source_agent_id", "target_agent_id"},
	Indexes:    [][]string{{"owner_id", "target_agent_id"}},
	ForeignKeys: []ForeignKey{
		{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"},
		{
			Columns: []string{"owner_id", "source_agent_id"}, Table: "pin_agents",
			RefColumns: []string{"owner_id", "id"}, OnDelete: "CASCADE",
		},
		{
			Columns: []string{"owner_id", "target_agent_id"}, Table: "pin_agents",
			RefColumns: []string{"owner_id", "id"}, OnDelete: "CASCADE",
		},
	},
}

// PinAgentTargetTables is shared by the fresh schema and the version 8 migrations.
var PinAgentTargetTables = []Table{PinAgentA2ATargetTable}

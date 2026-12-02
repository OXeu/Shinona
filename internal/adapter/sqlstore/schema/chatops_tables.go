package schema

// ChatOpsTables is shared by the fresh schema and the version 12 migrations.
var ChatOpsTables = []Table{
	{
		Name: "pin_agent_chatops_channels",
		Columns: []Column{
			{Name: "id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "pin_agent_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "name", Kind: KindText, Size: 191, NotNull: true},
			{Name: "provider", Kind: KindText, Size: 191, NotNull: true},
			{Name: "transport_mode", Kind: KindText, Size: 191, NotNull: true},
			{Name: "token_hash", Kind: KindText, Size: 191, NotNull: true},
			{Name: "bot_token", Kind: KindLongText, NotNull: true},
			{Name: "signing_secret", Kind: KindLongText, NotNull: true},
			{Name: "app_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "allowed_users", Kind: KindLongText, NotNull: true},
			{Name: "allowed_chats", Kind: KindLongText, NotNull: true},
			{Name: "admin_users", Kind: KindLongText, NotNull: true},
			{Name: "permission_override", Kind: KindText, Size: 191, NotNull: true},
			{Name: "enabled", Kind: KindBool, NotNull: true},
			{Name: "poll_offset", Kind: KindInteger, NotNull: true},
			{Name: "last_error", Kind: KindLongText, NotNull: true},
			{Name: "last_message_at", Kind: KindTime},
			{Name: "created_at", Kind: KindTime, NotNull: true},
			{Name: "updated_at", Kind: KindTime, NotNull: true},
		},
		PrimaryKey: []string{"id"},
		Uniques:    [][]string{{"token_hash"}},
		Indexes: [][]string{
			{"owner_id", "pin_agent_id", "created_at", "id"},
			{"enabled", "transport_mode", "id"},
		},
		ForeignKeys: []ForeignKey{
			{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"},
			{
				Columns: []string{"owner_id", "pin_agent_id"}, Table: "pin_agents",
				RefColumns: []string{"owner_id", "id"}, OnDelete: "CASCADE",
			},
		},
	},
	{
		Name: "web_push_subscriptions",
		Columns: []Column{
			{Name: "id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "endpoint", Kind: KindLongText, NotNull: true},
			{Name: "endpoint_hash", Kind: KindText, Size: 191, NotNull: true},
			{Name: "p256dh", Kind: KindLongText, NotNull: true},
			{Name: "auth", Kind: KindLongText, NotNull: true},
			{Name: "user_agent", Kind: KindLongText, NotNull: true},
			{Name: "last_used_at", Kind: KindTime},
			{Name: "created_at", Kind: KindTime, NotNull: true},
			{Name: "updated_at", Kind: KindTime, NotNull: true},
		},
		PrimaryKey:  []string{"id"},
		Uniques:     [][]string{{"owner_id", "endpoint_hash"}},
		Indexes:     [][]string{{"owner_id", "created_at", "id"}},
		ForeignKeys: []ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
}

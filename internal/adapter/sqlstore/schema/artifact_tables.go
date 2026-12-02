package schema

var ArtifactTables = []Table{
	{
		Name: "session_artifacts",
		Columns: []Column{
			{Name: "id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "session_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "turn_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "path", Kind: KindLongText, NotNull: true},
			{Name: "name", Kind: KindLongText, NotNull: true},
			{Name: "media_type", Kind: KindText, Size: 191, NotNull: true},
			{Name: "size_bytes", Kind: KindInteger, NotNull: true},
			{Name: "persisted", Kind: KindBool, NotNull: true},
			{Name: "summary", Kind: KindLongText, NotNull: true},
			{Name: "data", Kind: KindBlob},
			{Name: "created_at", Kind: KindTime, NotNull: true},
		},
		PrimaryKey: []string{"id"},
		Indexes:    [][]string{{"owner_id", "session_id", "created_at"}, {"owner_id", "turn_id", "created_at"}},
		ForeignKeys: []ForeignKey{
			{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"},
			{Columns: []string{"owner_id", "session_id"}, Table: "agent_sessions", RefColumns: []string{"owner_id", "id"}, OnDelete: "CASCADE"},
		},
	},
}

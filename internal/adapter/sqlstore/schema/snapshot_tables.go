package schema

var SnapshotTables = []Table{
	{
		Name: "sandbox_snapshots",
		Columns: []Column{
			{Name: "id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "owner_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "project_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "name", Kind: KindText, Size: 80, NotNull: true},
			{Name: "description", Kind: KindText, Size: 280, NotNull: true},
			{Name: "provider", Kind: KindText, Size: 64, NotNull: true},
			{Name: "template_ref", Kind: KindText, Size: 255, NotNull: true},
			{Name: "source_sandbox_id", Kind: KindText, Size: 191, NotNull: true},
			{Name: "size_bytes", Kind: KindInteger, NotNull: true},
			{Name: "created_at", Kind: KindTime, NotNull: true},
		},
		PrimaryKey:  []string{"id"},
		Indexes:     [][]string{{"owner_id", "created_at"}},
		ForeignKeys: []ForeignKey{{Columns: []string{"owner_id"}, Table: "users", RefColumns: []string{"id"}, OnDelete: "CASCADE"}},
	},
}

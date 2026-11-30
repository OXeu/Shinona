package schema

type Kind uint8

const (
	KindText Kind = iota
	KindLongText
	KindInteger
	KindBlob
	KindTime
	KindBool
)

type Column struct {
	Name      string
	Kind      Kind
	Size      int
	NotNull   bool
	Generated string
	Stored    bool
}

type ForeignKey struct {
	Columns    []string
	Table      string
	RefColumns []string
	OnDelete   string
}

type Table struct {
	Name        string
	Columns     []Column
	PrimaryKey  []string
	Uniques     [][]string
	Indexes     [][]string
	ForeignKeys []ForeignKey
}

//go:build !nosqlite

package schema

type SQLite struct{}

func (SQLite) Quote(identifier string) string {
	return "\"" + identifier + "\""
}

func (SQLite) ColumnType(column Column) string {
	switch column.Kind {
	case KindInteger:
		return "INTEGER"
	case KindBlob:
		return "BLOB"
	case KindTime:
		return "DATETIME"
	case KindBool:
		return "NUMERIC"
	default:
		return "TEXT"
	}
}

func (SQLite) GeneratedSuffix() string {
	return "VIRTUAL"
}

func (SQLite) TableSuffix() string {
	return ""
}

func (SQLite) InlineIndexes() bool {
	return false
}

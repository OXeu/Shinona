package schema

import "strconv"

type Postgres struct{}

func (Postgres) Quote(identifier string) string {
	return "\"" + identifier + "\""
}

func (Postgres) ColumnType(column Column) string {
	switch column.Kind {
	case KindInteger:
		return "bigint"
	case KindBool:
		return "boolean"
	case KindBlob:
		return "bytea"
	case KindTime:
		return "timestamptz"
	case KindLongText:
		return "text"
	default:
		size := column.Size
		if size <= 0 {
			size = 191
		}
		return "varchar(" + strconv.Itoa(size) + ")"
	}
}

func (Postgres) GeneratedSuffix() string {
	return "STORED"
}

func (Postgres) TableSuffix() string {
	return ""
}

func (Postgres) InlineIndexes() bool {
	return false
}

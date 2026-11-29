package schema

import "strconv"

type MySQL struct{}

func (MySQL) Quote(identifier string) string {
	return "`" + identifier + "`"
}

func (MySQL) ColumnType(column Column) string {
	switch column.Kind {
	case KindInteger:
		return "BIGINT"
	case KindBlob:
		return "LONGBLOB"
	case KindTime:
		return "DATETIME(6)"
	case KindBool:
		return "TINYINT(1)"
	case KindLongText:
		return "LONGTEXT"
	default:
		size := column.Size
		if size <= 0 {
			size = 191
		}
		return "VARCHAR(" + strconv.Itoa(size) + ")"
	}
}

func (MySQL) GeneratedSuffix() string {
	return "STORED"
}

func (MySQL) TableSuffix() string {
	return " ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin"
}

func (MySQL) InlineIndexes() bool {
	return true
}

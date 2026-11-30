package schema

import "strings"

type Dialect interface {
	ColumnType(column Column) string
	GeneratedSuffix() string
	TableSuffix() string
	Quote(identifier string) string
	InlineIndexes() bool
}

func Render(tables []Table, dialect Dialect) []string {
	var statements []string
	tables = orderTables(tables)
	for _, table := range tables {
		statements = append(statements, renderTable(table, dialect))
	}
	if !dialect.InlineIndexes() {
		for _, table := range tables {
			for _, index := range table.Indexes {
				statements = append(statements, renderIndex(table.Name, index, dialect))
			}
		}
	}
	return statements
}

func orderTables(tables []Table) []Table {
	pending := append([]Table(nil), tables...)
	ordered := make([]Table, 0, len(tables))
	emitted := map[string]bool{}
	for len(pending) > 0 {
		progress := false
		for index := 0; index < len(pending); index++ {
			if !ready(pending[index], emitted) {
				continue
			}
			ordered = append(ordered, pending[index])
			emitted[pending[index].Name] = true
			pending = append(pending[:index], pending[index+1:]...)
			progress = true
			break
		}
		if !progress {
			ordered = append(ordered, pending...)
			break
		}
	}
	return ordered
}

func ready(table Table, emitted map[string]bool) bool {
	for _, reference := range table.ForeignKeys {
		if reference.Table != table.Name && !emitted[reference.Table] {
			return false
		}
	}
	return true
}

func renderTable(table Table, dialect Dialect) string {
	definitions := make([]string, 0, len(table.Columns)+len(table.ForeignKeys)+2)
	for _, column := range table.Columns {
		definitions = append(definitions, RenderColumn(column, dialect))
	}
	if len(table.PrimaryKey) != 0 {
		definitions = append(definitions, "PRIMARY KEY ("+renderColumns(table.PrimaryKey, dialect)+")")
	}
	for _, unique := range table.Uniques {
		definitions = append(definitions, "UNIQUE ("+renderColumns(unique, dialect)+")")
	}
	if dialect.InlineIndexes() {
		for _, index := range table.Indexes {
			definitions = append(definitions, "INDEX "+dialect.Quote(IndexName(table.Name, index))+
				" ("+renderColumns(index, dialect)+")")
		}
	}
	for _, reference := range table.ForeignKeys {
		definition := "FOREIGN KEY (" + renderColumns(reference.Columns, dialect) + ") REFERENCES " +
			dialect.Quote(reference.Table) + " (" + renderColumns(reference.RefColumns, dialect) + ")"
		if reference.OnDelete != "" {
			definition += " ON DELETE " + reference.OnDelete
		}
		definitions = append(definitions, definition)
	}
	return "CREATE TABLE " + dialect.Quote(table.Name) + " (\n\t" +
		strings.Join(definitions, ",\n\t") + "\n)" + dialect.TableSuffix()
}

func RenderColumn(column Column, dialect Dialect) string {
	definition := dialect.Quote(column.Name) + " " + dialect.ColumnType(column)
	if column.Generated != "" {
		suffix := dialect.GeneratedSuffix()
		if column.Stored {
			suffix = "STORED"
		}
		definition += " GENERATED ALWAYS AS (" + column.Generated + ") " + suffix
	} else if column.NotNull {
		definition += " NOT NULL"
	}
	return definition
}

func renderColumns(columns []string, dialect Dialect) string {
	quoted := make([]string, 0, len(columns))
	for _, column := range columns {
		quoted = append(quoted, dialect.Quote(column))
	}
	return strings.Join(quoted, ", ")
}

func renderIndex(table string, columns []string, dialect Dialect) string {
	return "CREATE INDEX " + dialect.Quote(IndexName(table, columns)) + " ON " +
		dialect.Quote(table) + " (" + renderColumns(columns, dialect) + ")"
}

func IndexName(table string, columns []string) string {
	name := "idx_" + table + "_" + strings.Join(columns, "_")
	if len(name) <= 64 {
		return name
	}
	return name[:64]
}

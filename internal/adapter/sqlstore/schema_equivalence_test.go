//go:build !nosqlite

package sqlstore

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/dbtest"
)

var legacyTables = map[string]bool{"workspace_roots": true}

type schemaColumn struct {
	Name       string
	Affinity   string
	NotNull    bool
	PrimaryKey bool
}

type schemaTable struct {
	Columns     map[string]schemaColumn
	PrimaryKey  []string
	ForeignKeys []string
	Uniques     []string
	Indexes     []string
}

type schemaModel map[string]schemaTable

func affinityOfSQLite(declared string) string {
	upper := strings.ToUpper(declared)
	switch {
	case strings.Contains(upper, "DATE"), strings.Contains(upper, "TIME"):
		return "time"
	case strings.Contains(upper, "CHAR"), strings.Contains(upper, "TEXT"), strings.Contains(upper, "CLOB"):
		return "text"
	case strings.Contains(upper, "BLOB"), upper == "":
		return "blob"
	default:
		return "number"
	}
}

func affinityOfMySQL(declared string) string {
	switch strings.ToLower(declared) {
	case "tinyint", "smallint", "mediumint", "int", "integer", "bigint", "year", "bit":
		return "number"
	case "decimal", "numeric", "float", "double":
		return "number"
	case "date", "datetime", "timestamp", "time":
		return "time"
	case "binary", "varbinary", "tinyblob", "blob", "mediumblob", "longblob":
		return "blob"
	default:
		return "text"
	}
}

func inspectSQLite(t *testing.T, db *gorm.DB) schemaModel {
	t.Helper()
	store := struct{ db *gorm.DB }{db: db}
	model := schemaModel{}
	var names []string
	if err := store.db.Raw(`SELECT name FROM sqlite_master WHERE type = 'table'
		AND name NOT LIKE 'sqlite_%'`).Scan(&names).Error; err != nil {
		t.Fatalf("list sqlite tables: %v", err)
	}
	for _, name := range names {
		if legacyTables[name] {
			continue
		}
		var columns []struct {
			Name    string
			Type    string
			NotNull int
			PK      int
		}
		if err := store.db.Raw(`SELECT name, type, "notnull" AS not_null, pk FROM pragma_table_xinfo(?)`, name).
			Scan(&columns).Error; err != nil {
			t.Fatalf("table info %s: %v", name, err)
		}
		table := schemaTable{Columns: map[string]schemaColumn{}}
		for _, column := range columns {
			table.Columns[column.Name] = schemaColumn{
				Name:       column.Name,
				Affinity:   affinityOfSQLite(column.Type),
				NotNull:    column.NotNull != 0,
				PrimaryKey: column.PK != 0,
			}
			if column.PK != 0 {
				table.PrimaryKey = append(table.PrimaryKey, column.Name)
			}
		}
		var indexes []struct {
			Name       string `gorm:"column:name"`
			UniqueFlag int    `gorm:"column:unique_flag"`
			Origin     string `gorm:"column:origin"`
			Partial    int    `gorm:"column:partial"`
		}
		if err := store.db.Raw(`SELECT name, "unique" AS unique_flag, origin, partial FROM pragma_index_list(?)`, name).
			Scan(&indexes).Error; err != nil {
			t.Fatalf("index list %s: %v", name, err)
		}
		for _, index := range indexes {
			if index.Origin == "pk" {
				continue
			}
			var defined []struct {
				Name string
			}
			if err := store.db.Raw(`SELECT name FROM pragma_index_info(?)`, index.Name).Scan(&defined).Error; err != nil {
				t.Fatalf("index info %s: %v", index.Name, err)
			}
			columns := make([]string, 0, len(defined))
			for _, item := range defined {
				columns = append(columns, item.Name)
			}
			key := strings.Join(columns, ",")
			if index.UniqueFlag != 0 && index.Partial == 0 {
				table.Uniques = append(table.Uniques, key)
			} else {
				table.Indexes = append(table.Indexes, key)
			}
		}
		var references []sqliteReference
		if err := store.db.Raw(`SELECT id, seq, "table", "from", "to" FROM pragma_foreign_key_list(?) ORDER BY id, seq`, name).
			Scan(&references).Error; err != nil {
			t.Fatalf("foreign keys %s: %v", name, err)
		}
		table.ForeignKeys = groupReferences(references)
		table.Uniques = dropPrimaryKey(table.Uniques, table.PrimaryKey)
		normalizeTable(&table)
		model[name] = table
	}
	return model
}

func dropPrimaryKey(uniqueKeys, primaryKey []string) []string {
	kept := make([]string, 0, len(uniqueKeys))
	pk := strings.Join(primaryKey, ",")
	for _, key := range uniqueKeys {
		if key != pk {
			kept = append(kept, key)
		}
	}
	return kept
}

func inspectMySQL(t *testing.T, db *gorm.DB, schema string) schemaModel {
	t.Helper()
	store := struct{ db *gorm.DB }{db: db}
	model := schemaModel{}
	var names []string
	if err := store.db.Raw(`SELECT TABLE_NAME FROM information_schema.TABLES
		WHERE TABLE_SCHEMA = ? AND TABLE_NAME <> 'schema_migrations' ORDER BY TABLE_NAME`, schema).
		Scan(&names).Error; err != nil {
		t.Fatalf("list mysql tables: %v", err)
	}
	for _, name := range names {
		if legacyTables[name] {
			continue
		}
		var columns []struct {
			Name     string `gorm:"column:COLUMN_NAME"`
			DataType string `gorm:"column:DATA_TYPE"`
			Nullable string `gorm:"column:IS_NULLABLE"`
			Key      string `gorm:"column:COLUMN_KEY"`
		}
		if err := store.db.Raw(`SELECT COLUMN_NAME, DATA_TYPE, IS_NULLABLE, COLUMN_KEY
			FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?
			ORDER BY ORDINAL_POSITION`, schema, name).Scan(&columns).Error; err != nil {
			t.Fatalf("columns %s: %v", name, err)
		}
		table := schemaTable{Columns: map[string]schemaColumn{}}
		for _, column := range columns {
			table.Columns[column.Name] = schemaColumn{
				Name:       column.Name,
				Affinity:   affinityOfMySQL(column.DataType),
				NotNull:    column.Nullable == "NO",
				PrimaryKey: column.Key == "PRI",
			}
			if column.Key == "PRI" {
				table.PrimaryKey = append(table.PrimaryKey, column.Name)
			}
		}
		var indexes []struct {
			IndexName  string `gorm:"column:INDEX_NAME"`
			ColumnName string `gorm:"column:COLUMN_NAME"`
			NonUnique  int    `gorm:"column:NON_UNIQUE"`
		}
		if err := store.db.Raw(`SELECT INDEX_NAME, COLUMN_NAME, NON_UNIQUE FROM information_schema.STATISTICS
			WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? ORDER BY INDEX_NAME, SEQ_IN_INDEX`, schema, name).
			Scan(&indexes).Error; err != nil {
			t.Fatalf("indexes %s: %v", name, err)
		}
		grouped := map[string][]string{}
		unique := map[string]bool{}
		for _, index := range indexes {
			if index.IndexName == "PRIMARY" {
				continue
			}
			grouped[index.IndexName] = append(grouped[index.IndexName], index.ColumnName)
			unique[index.IndexName] = index.NonUnique == 0
		}
		for indexName, columns := range grouped {
			key := strings.Join(columns, ",")
			if unique[indexName] {
				table.Uniques = append(table.Uniques, key)
			} else {
				table.Indexes = append(table.Indexes, key)
			}
		}
		var references []struct {
			Constraint       string `gorm:"column:CONSTRAINT_NAME"`
			ColumnName       string `gorm:"column:COLUMN_NAME"`
			ReferencedTable  string `gorm:"column:REFERENCED_TABLE_NAME"`
			ReferencedColumn string `gorm:"column:REFERENCED_COLUMN_NAME"`
		}
		if err := store.db.Raw(`SELECT CONSTRAINT_NAME, COLUMN_NAME, REFERENCED_TABLE_NAME, REFERENCED_COLUMN_NAME
			FROM information_schema.KEY_COLUMN_USAGE WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?
			AND REFERENCED_TABLE_NAME IS NOT NULL ORDER BY CONSTRAINT_NAME, ORDINAL_POSITION`, schema, name).
			Scan(&references).Error; err != nil {
			t.Fatalf("foreign keys %s: %v", name, err)
		}
		byConstraint := map[string][]string{}
		targetByConstraint := map[string]string{}
		for _, reference := range references {
			byConstraint[reference.Constraint] = append(byConstraint[reference.Constraint], reference.ColumnName)
			pair := reference.ReferencedTable + "." + reference.ReferencedColumn
			if current := targetByConstraint[reference.Constraint]; current == "" {
				targetByConstraint[reference.Constraint] = pair
			} else {
				targetByConstraint[reference.Constraint] = current + "+" + pair
			}
		}
		for constraint, columns := range byConstraint {
			table.ForeignKeys = append(table.ForeignKeys,
				strings.Join(columns, "+")+"->"+targetByConstraint[constraint])
		}
		normalizeTable(&table)
		model[name] = table
	}
	return model
}

func schemaName(dsn string) (string, error) {
	trimmed := strings.TrimPrefix(dsn, mysqlScheme)
	slash := strings.Index(trimmed, "/")
	if slash < 0 {
		return "", fmt.Errorf("no database name in %q", dsn)
	}
	return trimmed[slash+1:], nil
}

func normalizeTable(table *schemaTable) {
	sort.Strings(table.PrimaryKey)
	sort.Strings(table.ForeignKeys)
	sort.Strings(table.Uniques)
	sort.Strings(table.Indexes)
	table.Uniques = slices.Compact(slices.Clone(table.Uniques))
}

func TestSchemaEnginesAgree(t *testing.T) {
	ctx := t.Context()
	sqliteStore, err := OpenWithConfig(ctx, filepath.Join(t.TempDir(), "schema.db"), DefaultConfig())
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = sqliteStore.Close() })
	mysqlDSN := dbtest.EngineEmptyDSN(t, dbtest.EngineMySQL)
	mysqlSchema, err := schemaName(mysqlDSN)
	if err != nil {
		t.Fatalf("read schema name: %v", err)
	}
	mysqlStore, err := OpenWithConfig(ctx, mysqlDSN, DefaultConfig())
	if err != nil {
		t.Fatalf("open mysql: %v", err)
	}
	t.Cleanup(func() { _ = mysqlStore.Close() })
	sqlite := inspectSQLite(t, sqliteStore.db)
	mysql := inspectMySQL(t, mysqlStore.db, mysqlSchema)
	for _, name := range sortedTableNames(sqlite) {
		other, ok := mysql[name]
		if !ok {
			t.Errorf("%s exists on SQLite and not on MySQL", name)
			continue
		}
		compareTables(t, name, sqlite[name], other)
	}
	for _, name := range sortedTableNames(mysql) {
		if _, ok := sqlite[name]; !ok {
			t.Errorf("%s exists on MySQL and not on SQLite", name)
		}
	}
}

func sortedTableNames(model schemaModel) []string {
	names := make([]string, 0, len(model))
	for name := range model {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func compareTables(t *testing.T, name string, sqlite, mysql schemaTable) {
	t.Helper()
	for column, left := range sqlite.Columns {
		right, ok := mysql.Columns[column]
		if !ok {
			t.Errorf("%s.%s exists on SQLite and not on MySQL", name, column)
			continue
		}
		if !left.PrimaryKey && !right.PrimaryKey && left.NotNull != right.NotNull {
			t.Errorf("%s.%s not null differs: SQLite %v, MySQL %v", name, column, left.NotNull, right.NotNull)
		}
		if left.Affinity != right.Affinity {
			t.Errorf("%s.%s type differs: SQLite %s, MySQL %s", name, column, left.Affinity, right.Affinity)
		}
	}
	for column := range mysql.Columns {
		if _, ok := sqlite.Columns[column]; !ok {
			t.Errorf("%s.%s exists on MySQL and not on SQLite", name, column)
		}
	}
	if !slices.Equal(sqlite.PrimaryKey, mysql.PrimaryKey) {
		t.Errorf("%s primary key differs: SQLite %v, MySQL %v", name, sqlite.PrimaryKey, mysql.PrimaryKey)
	}
	if !slices.Equal(sqlite.ForeignKeys, mysql.ForeignKeys) {
		t.Errorf("%s foreign keys differ: SQLite %v, MySQL %v", name, sqlite.ForeignKeys, mysql.ForeignKeys)
	}
	if !slices.Equal(sqlite.Uniques, mysql.Uniques) {
		t.Errorf("%s unique keys differ: SQLite %v, MySQL %v", name, sqlite.Uniques, mysql.Uniques)
	}
}

type sqliteReference struct {
	ID       int    `gorm:"column:id"`
	Sequence int    `gorm:"column:seq"`
	Table    string `gorm:"column:table"`
	From     string `gorm:"column:from"`
	To       string `gorm:"column:to"`
}

func groupReferences(references []sqliteReference) []string {
	grouped := map[int][]string{}
	targets := map[int]string{}
	var order []int
	for _, reference := range references {
		if _, ok := grouped[reference.ID]; !ok {
			order = append(order, reference.ID)
		}
		grouped[reference.ID] = append(grouped[reference.ID], reference.From)
		target := reference.To
		if target == "" {
			target = "id"
		}
		pair := reference.Table + "." + target
		if current := targets[reference.ID]; current == "" {
			targets[reference.ID] = pair
		} else {
			targets[reference.ID] = current + "+" + pair
		}
	}
	keys := make([]string, 0, len(order))
	for _, id := range order {
		keys = append(keys, strings.Join(grouped[id], "+")+"->"+targets[id])
	}
	return keys
}

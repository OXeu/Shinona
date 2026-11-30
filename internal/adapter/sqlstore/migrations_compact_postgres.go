package sqlstore

import (
	"fmt"
	"slices"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

func migratePostgresProjectsAndSessions(db *gorm.DB) error {
	dialect := schema.Postgres{}
	if err := ensureCompactColumns(db, dialect, "projects", compactProjectColumns); err != nil {
		return err
	}
	if err := ensurePostgresProjectsPrimaryKey(db, dialect); err != nil {
		return err
	}
	if err := backfillDefaultProjects(db); err != nil {
		return err
	}
	if err := ensurePostgresProjectsSSHConstraint(db, dialect); err != nil {
		return err
	}
	if err := backfillAndDropProjectExtensions(db, dialect); err != nil {
		return err
	}
	for _, table := range []string{"agent_sessions", "e2b_project_workspaces"} {
		if err := dropPostgresProjectRef(db, dialect, table); err != nil {
			return err
		}
	}
	if err := dropPostgresRedundantProjectUnique(db, dialect); err != nil {
		return err
	}
	for _, target := range []struct {
		table    string
		onDelete string
	}{
		{"agent_sessions", ""},
		{"e2b_project_workspaces", " ON DELETE CASCADE"},
	} {
		if err := ensurePostgresProjectFK(db, dialect, target.table, target.onDelete); err != nil {
			return err
		}
	}
	return installPostgresRevisionTriggers(db)
}

func ensurePostgresProjectsPrimaryKey(db *gorm.DB, dialect schema.Dialect) error {
	var rows []struct {
		ConName string `gorm:"column:conname"`
		AttName string `gorm:"column:attname"`
	}
	if err := db.Raw(`SELECT c.conname, a.attname
		FROM pg_constraint c
		JOIN LATERAL unnest(c.conkey) WITH ORDINALITY AS k(attnum, ord) ON true
		JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = k.attnum
		WHERE c.conrelid = to_regclass('projects') AND c.contype = 'p'
		ORDER BY k.ord`).Scan(&rows).Error; err != nil {
		return err
	}
	cols := make([]string, 0, len(rows))
	var conName string
	for _, row := range rows {
		conName = row.ConName
		cols = append(cols, row.AttName)
	}
	if slices.Equal(cols, []string{"owner_id", "id"}) {
		return nil
	}
	if conName != "" {
		if err := db.Exec(`ALTER TABLE "projects" DROP CONSTRAINT ` + dialect.Quote(conName)).Error; err != nil {
			return err
		}
	}
	return db.Exec(`ALTER TABLE "projects" ADD PRIMARY KEY ("owner_id", "id")`).Error
}

func ensurePostgresProjectsSSHConstraint(db *gorm.DB, dialect schema.Dialect) error {
	idxName := schema.IndexName("projects", []string{"owner_id", "ssh_server_id"})
	indexSQL := `CREATE INDEX IF NOT EXISTS ` + dialect.Quote(idxName) + ` ON "projects" ("owner_id", "ssh_server_id")`
	if err := db.Exec(indexSQL).Error; err != nil {
		return err
	}
	var fkCount int64
	if err := db.Raw(`SELECT COUNT(*) FROM pg_constraint
		WHERE conrelid = to_regclass('projects') AND contype = 'f' AND confrelid = to_regclass('ssh_servers')`).
		Row().Scan(&fkCount); err != nil {
		return err
	}
	if fkCount == 0 {
		return db.Exec(`ALTER TABLE "projects" ADD FOREIGN KEY ("owner_id", "ssh_server_id") REFERENCES "ssh_servers" ("owner_id", "id")`).Error
	}
	return nil
}

func dropPostgresProjectRef(db *gorm.DB, dialect schema.Dialect, table string) error {
	cols, err := oidcMigrationColumns(db, table)
	if err != nil {
		return err
	}
	if !slices.Contains(cols, "project_ref") {
		return nil
	}
	var fkNames []string
	if err := db.Raw(`SELECT conname FROM pg_constraint
		WHERE conrelid = to_regclass(?) AND contype = 'f' AND confrelid = to_regclass('projects')`, table).
		Scan(&fkNames).Error; err != nil {
		return err
	}
	for _, fk := range fkNames {
		if err := db.Exec("ALTER TABLE " + dialect.Quote(table) + " DROP CONSTRAINT " + dialect.Quote(fk)).Error; err != nil {
			return err
		}
	}
	var idxNames []string
	if err := db.Raw(`SELECT ic.relname
		FROM pg_index i
		JOIN pg_class ic ON ic.oid = i.indexrelid
		JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY(i.indkey)
		WHERE i.indrelid = to_regclass(?) AND a.attname = 'project_ref' AND NOT i.indisprimary`, table).
		Scan(&idxNames).Error; err != nil {
		return err
	}
	for _, idx := range idxNames {
		if err := db.Exec("DROP INDEX IF EXISTS " + dialect.Quote(idx)).Error; err != nil {
			return err
		}
	}
	return db.Exec("ALTER TABLE " + dialect.Quote(table) + ` DROP COLUMN "project_ref"`).Error
}

func dropPostgresRedundantProjectUnique(db *gorm.DB, dialect schema.Dialect) error {
	var rows []struct {
		ConName string `gorm:"column:conname"`
		AttName string `gorm:"column:attname"`
	}
	if err := db.Raw(`SELECT c.conname, a.attname
		FROM pg_constraint c
		JOIN LATERAL unnest(c.conkey) WITH ORDINALITY AS k(attnum, ord) ON true
		JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = k.attnum
		WHERE c.conrelid = to_regclass('projects') AND c.contype = 'u'
		ORDER BY c.conname, k.ord`).Scan(&rows).Error; err != nil {
		return err
	}
	grouped := map[string][]string{}
	for _, row := range rows {
		grouped[row.ConName] = append(grouped[row.ConName], row.AttName)
	}
	for conName, cols := range grouped {
		if slices.Equal(cols, []string{"owner_id", "id"}) || slices.Equal(cols, []string{"id", "owner_id"}) {
			if err := db.Exec(`ALTER TABLE "projects" DROP CONSTRAINT ` + dialect.Quote(conName)).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func ensurePostgresProjectFK(db *gorm.DB, dialect schema.Dialect, table, onDelete string) error {
	var fkCount int64
	if err := db.Raw(`SELECT COUNT(*) FROM pg_constraint
		WHERE conrelid = to_regclass(?) AND contype = 'f' AND confrelid = to_regclass('projects')`, table).
		Row().Scan(&fkCount); err != nil {
		return err
	}
	if fkCount != 0 {
		return nil
	}
	statement := fmt.Sprintf(`ALTER TABLE %s ADD FOREIGN KEY ("owner_id", "project_id") REFERENCES "projects" ("owner_id", "id")%s`,
		dialect.Quote(table), onDelete)
	return db.Exec(statement).Error
}

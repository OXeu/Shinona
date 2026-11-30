package sqlstore

import (
	"fmt"
	"slices"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

func migrateMySQLProjectsAndSessions(db *gorm.DB) error {
	dialect := schema.MySQL{}
	if err := ensureCompactColumns(db, dialect, "projects", compactProjectColumns); err != nil {
		return err
	}
	if err := ensureMySQLProjectsPrimaryKey(db); err != nil {
		return err
	}
	if err := backfillDefaultProjects(db); err != nil {
		return err
	}
	if err := ensureMySQLProjectsSSHConstraint(db, dialect); err != nil {
		return err
	}
	if err := backfillAndDropProjectExtensions(db, dialect); err != nil {
		return err
	}
	for _, table := range []string{"agent_sessions", "e2b_project_workspaces"} {
		if err := dropMySQLProjectRef(db, dialect, table); err != nil {
			return err
		}
	}
	if err := dropMySQLRedundantProjectUnique(db, dialect); err != nil {
		return err
	}
	for _, target := range []struct {
		table    string
		onDelete string
	}{
		{"agent_sessions", ""},
		{"e2b_project_workspaces", " ON DELETE CASCADE"},
	} {
		if err := ensureMySQLProjectFK(db, dialect, target.table, target.onDelete); err != nil {
			return err
		}
	}
	return installMySQLRevisionTriggers(db)
}

func ensureMySQLProjectsPrimaryKey(db *gorm.DB) error {
	var pkCols []string
	if err := db.Raw(`SELECT COLUMN_NAME FROM information_schema.KEY_COLUMN_USAGE
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'projects' AND CONSTRAINT_NAME = 'PRIMARY'
		ORDER BY ORDINAL_POSITION`).Scan(&pkCols).Error; err != nil {
		return err
	}
	if slices.Equal(pkCols, []string{"owner_id", "id"}) {
		return nil
	}
	return db.Exec("ALTER TABLE `projects` DROP PRIMARY KEY, ADD PRIMARY KEY (`owner_id`, `id`)").Error
}

func ensureMySQLProjectsSSHConstraint(db *gorm.DB, dialect schema.Dialect) error {
	idxName := schema.IndexName("projects", []string{"owner_id", "ssh_server_id"})
	var idxCount int64
	if err := db.Raw(`SELECT COUNT(*) FROM information_schema.STATISTICS
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'projects' AND INDEX_NAME = ?`, idxName).
		Row().Scan(&idxCount); err != nil {
		return err
	}
	if idxCount == 0 {
		if err := db.Exec("ALTER TABLE `projects` ADD INDEX " + dialect.Quote(idxName) + " (`owner_id`, `ssh_server_id`)").Error; err != nil {
			return err
		}
	}
	var fkCount int64
	if err := db.Raw(`SELECT COUNT(*) FROM information_schema.KEY_COLUMN_USAGE
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'projects' AND REFERENCED_TABLE_NAME = 'ssh_servers'`).
		Row().Scan(&fkCount); err != nil {
		return err
	}
	if fkCount == 0 {
		return db.Exec("ALTER TABLE `projects` ADD FOREIGN KEY (`owner_id`, `ssh_server_id`) REFERENCES `ssh_servers` (`owner_id`, `id`)").Error
	}
	return nil
}

func dropMySQLProjectRef(db *gorm.DB, dialect schema.Dialect, table string) error {
	cols, err := oidcMigrationColumns(db, table)
	if err != nil {
		return err
	}
	if !slices.Contains(cols, "project_ref") {
		return nil
	}
	var fkNames []string
	if err := db.Raw(`SELECT DISTINCT CONSTRAINT_NAME FROM information_schema.KEY_COLUMN_USAGE
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND REFERENCED_TABLE_NAME = 'projects'`, table).
		Scan(&fkNames).Error; err != nil {
		return err
	}
	for _, fk := range fkNames {
		if err := db.Exec("ALTER TABLE " + dialect.Quote(table) + " DROP FOREIGN KEY " + dialect.Quote(fk)).Error; err != nil {
			return err
		}
	}
	var idxNames []string
	if err := db.Raw(`SELECT DISTINCT INDEX_NAME FROM information_schema.STATISTICS
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = 'project_ref'`, table).
		Scan(&idxNames).Error; err != nil {
		return err
	}
	for _, idx := range idxNames {
		if err := db.Exec("ALTER TABLE " + dialect.Quote(table) + " DROP INDEX " + dialect.Quote(idx)).Error; err != nil {
			return err
		}
	}
	return db.Exec("ALTER TABLE " + dialect.Quote(table) + " DROP COLUMN `project_ref`").Error
}

func dropMySQLRedundantProjectUnique(db *gorm.DB, dialect schema.Dialect) error {
	var rows []struct {
		IndexName  string `gorm:"column:INDEX_NAME"`
		ColumnName string `gorm:"column:COLUMN_NAME"`
	}
	if err := db.Raw(`SELECT INDEX_NAME, COLUMN_NAME FROM information_schema.STATISTICS
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'projects' AND NON_UNIQUE = 0 AND INDEX_NAME <> 'PRIMARY'
		ORDER BY INDEX_NAME, SEQ_IN_INDEX`).Scan(&rows).Error; err != nil {
		return err
	}
	grouped := map[string][]string{}
	for _, row := range rows {
		grouped[row.IndexName] = append(grouped[row.IndexName], row.ColumnName)
	}
	for idxName, cols := range grouped {
		if slices.Equal(cols, []string{"owner_id", "id"}) || slices.Equal(cols, []string{"id", "owner_id"}) {
			if err := db.Exec("ALTER TABLE `projects` DROP INDEX " + dialect.Quote(idxName)).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func ensureMySQLProjectFK(db *gorm.DB, dialect schema.Dialect, table, onDelete string) error {
	var fkCount int64
	if err := db.Raw(`SELECT COUNT(*) FROM information_schema.KEY_COLUMN_USAGE
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND REFERENCED_TABLE_NAME = 'projects'`, table).
		Row().Scan(&fkCount); err != nil {
		return err
	}
	if fkCount != 0 {
		return nil
	}
	statement := fmt.Sprintf("ALTER TABLE %s ADD FOREIGN KEY (`owner_id`, `project_id`) REFERENCES `projects` (`owner_id`, `id`)%s",
		dialect.Quote(table), onDelete)
	return db.Exec(statement).Error
}

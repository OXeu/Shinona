//go:build !nosqlite

package sqlstore

import (
	"fmt"
	"slices"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

func migrateSQLiteCompactSchema(db *gorm.DB) error {
	dialect := schema.SQLite{}
	if err := migrateCompactCommon(db, dialect); err != nil {
		return err
	}
	projectCols, err := oidcMigrationColumns(db, "projects")
	if err != nil {
		return err
	}
	sessionCols, err := oidcMigrationColumns(db, "agent_sessions")
	if err != nil {
		return err
	}
	e2bCols, err := oidcMigrationColumns(db, "e2b_project_workspaces")
	if err != nil {
		return err
	}
	hasSandbox, err := tableExists(db, "project_sandbox_settings")
	if err != nil {
		return err
	}
	hasRoots, err := tableExists(db, "project_workspace_roots")
	if err != nil {
		return err
	}
	needsRebuild := !slices.Contains(projectCols, "workspace_root") ||
		slices.Contains(sessionCols, "project_ref") ||
		slices.Contains(e2bCols, "project_ref") ||
		hasSandbox || hasRoots
	if !needsRebuild {
		return backfillDefaultProjects(db)
	}
	if !slices.Contains(projectCols, "workspace_root") {
		if err := rebuildSQLiteTable(db, dialect, "projects", `INSERT INTO projects (id, owner_id, name)
			SELECT id, owner_id, name FROM projects_before_compact`); err != nil {
			return err
		}
	}
	if err := backfillDefaultProjects(db); err != nil {
		return err
	}
	if err := backfillAndDropProjectExtensions(db, dialect); err != nil {
		return err
	}
	if slices.Contains(sessionCols, "project_ref") {
		if err := rebuildSQLiteTable(db, dialect, "agent_sessions", `INSERT INTO agent_sessions (
				id, owner_id, project_id, title, turn_count, created_at, updated_at, pinned, custom_title, read_through, archived_at
			) SELECT id, owner_id, project_id, title, turn_count, created_at, updated_at, pinned, custom_title, read_through, archived_at
			FROM agent_sessions_before_compact`); err != nil {
			return err
		}
	}
	if slices.Contains(e2bCols, "project_ref") {
		if err := rebuildSQLiteTable(db, dialect, "e2b_project_workspaces", `INSERT INTO e2b_project_workspaces (
				owner_id, project_id, endpoint, sandbox_id, credentials
			) SELECT owner_id, project_id, endpoint, sandbox_id, credentials
			FROM e2b_project_workspaces_before_compact`); err != nil {
			return err
		}
	}
	return installSessionListRevisionTriggers(db, "")
}

func rebuildSQLiteTable(db *gorm.DB, dialect schema.Dialect, name, copySQL string) error {
	var target *schema.Table
	for i := range schema.Tables {
		if schema.Tables[i].Name == name {
			target = &schema.Tables[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("missing schema definition for %s", name)
	}
	statements := schema.Render([]schema.Table{*target}, dialect)
	backup := name + "_before_compact"
	if err := db.Exec("ALTER TABLE " + dialect.Quote(name) + " RENAME TO " + dialect.Quote(backup)).Error; err != nil {
		return err
	}
	if err := db.Exec(statements[0]).Error; err != nil {
		return err
	}
	if err := db.Exec(copySQL).Error; err != nil {
		return err
	}
	if err := db.Exec("DROP TABLE " + dialect.Quote(backup)).Error; err != nil {
		return err
	}
	for _, indexStmt := range statements[1:] {
		if err := db.Exec(indexStmt).Error; err != nil {
			return err
		}
	}
	return nil
}

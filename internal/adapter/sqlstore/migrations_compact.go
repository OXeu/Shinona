package sqlstore

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

func migrateCompactSchema(db *gorm.DB, dialect schema.Dialect) error {
	if err := migrateCompactCommon(db, dialect); err != nil {
		return err
	}
	switch engineOf(db) {
	case engineMySQL:
		return migrateMySQLProjectsAndSessions(db)
	case enginePostgres:
		return migratePostgresProjectsAndSessions(db)
	default:
		return fmt.Errorf("unsupported engine for compact migration: %s", engineOf(db))
	}
}

func migrateCompactCommon(db *gorm.DB, dialect schema.Dialect) error {
	if err := migrateInstanceState(db, dialect); err != nil {
		return err
	}
	if err := migrateKeyValueSettings(db, dialect, "instance_settings", "instance_setting_values", "instance_setting_secrets",
		[]string{"setting_key", "value"}, []string{"setting_key"}); err != nil {
		return err
	}
	if err := migrateKeyValueSettings(db, dialect, "model_settings", "model_setting_values", "model_setting_secrets",
		[]string{"owner_id", "setting_key", "value"}, []string{"owner_id", "setting_key"}); err != nil {
		return err
	}
	if err := migrateMCPServers(db, dialect); err != nil {
		return err
	}
	return migrateUserPreferences(db, dialect)
}

func migrateInstanceState(db *gorm.DB, dialect schema.Dialect) error {
	if err := createSchemaTable(db, dialect, "instance_state", true); err != nil {
		return err
	}
	var exists bool
	if err := db.Raw("SELECT EXISTS (SELECT 1 FROM instance_state WHERE id = 1)").Row().Scan(&exists); err != nil {
		return err
	}
	if !exists {
		revision, err := readLegacyRevision(db)
		if err != nil {
			return err
		}
		claimed, err := readLegacyClaimed(db)
		if err != nil {
			return err
		}
		if err := db.Exec("INSERT INTO instance_state (id, settings_revision, oidc_claimed) VALUES (?, ?, ?)",
			1, revision, claimed).Error; err != nil {
			return err
		}
	}
	for _, legacy := range []string{"instance_settings_revision", "oidc_bootstrap"} {
		if err := db.Exec("DROP TABLE IF EXISTS " + dialect.Quote(legacy)).Error; err != nil {
			return err
		}
	}
	return nil
}

func readLegacyRevision(db *gorm.DB) (int64, error) {
	exists, err := tableExists(db, "instance_settings_revision")
	if err != nil || !exists {
		return 0, err
	}
	var revision int64
	err = db.Raw("SELECT revision FROM instance_settings_revision WHERE id = 1").Row().Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return revision, err
}

func readLegacyClaimed(db *gorm.DB) (bool, error) {
	exists, err := tableExists(db, "oidc_bootstrap")
	if err != nil {
		return false, err
	}
	if exists {
		var claimed bool
		err := db.Raw("SELECT claimed FROM oidc_bootstrap WHERE id = 1").Row().Scan(&claimed)
		if err == nil {
			return claimed, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}
	var hasUsers bool
	err = db.Raw("SELECT EXISTS (SELECT 1 FROM users)").Row().Scan(&hasUsers)
	return hasUsers, err
}

func migrateKeyValueSettings(db *gorm.DB, dialect schema.Dialect, target, valuesTable, secretsTable string,
	columns, keyColumns []string,
) error {
	if err := createSchemaTable(db, dialect, target, true); err != nil {
		return err
	}
	quotedTarget := dialect.Quote(target)
	targetCols := make([]string, 0, len(columns))
	srcCols := make([]string, 0, len(columns))
	for _, column := range columns {
		quoted := dialect.Quote(column)
		targetCols = append(targetCols, quoted)
		srcCols = append(srcCols, "src."+quoted)
	}
	predicates := make([]string, 0, len(keyColumns))
	for _, column := range keyColumns {
		quoted := dialect.Quote(column)
		predicates = append(predicates, "dst."+quoted+" = src."+quoted)
	}
	for _, legacy := range []string{valuesTable, secretsTable} {
		exists, err := tableExists(db, legacy)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		quotedLegacy := dialect.Quote(legacy)
		statement := fmt.Sprintf(
			"INSERT INTO %s (%s) SELECT %s FROM %s AS src WHERE NOT EXISTS (SELECT 1 FROM %s AS dst WHERE %s)",
			quotedTarget, strings.Join(targetCols, ", "), strings.Join(srcCols, ", "),
			quotedLegacy, quotedTarget, strings.Join(predicates, " AND "),
		)
		if err := db.Exec(statement).Error; err != nil {
			return err
		}
		if err := db.Exec("DROP TABLE IF EXISTS " + quotedLegacy).Error; err != nil {
			return err
		}
	}
	return nil
}

func migrateMCPServers(db *gorm.DB, dialect schema.Dialect) error {
	if err := ensureCompactColumns(db, dialect, "mcp_servers", []schema.Column{
		{Name: "bearer_token", Kind: schema.KindLongText},
		{Name: "client_secret", Kind: schema.KindLongText},
	}); err != nil {
		return err
	}
	exists, err := tableExists(db, "mcp_server_secrets")
	if err != nil || !exists {
		return err
	}
	if err := db.Exec(`UPDATE mcp_servers
		SET bearer_token = COALESCE((
				SELECT c.bearer_token FROM mcp_server_secrets AS c
				WHERE c.owner_id = mcp_servers.owner_id AND c.name = mcp_servers.name
			), mcp_servers.bearer_token),
			client_secret = COALESCE((
				SELECT c.client_secret FROM mcp_server_secrets AS c
				WHERE c.owner_id = mcp_servers.owner_id AND c.name = mcp_servers.name
			), mcp_servers.client_secret)
		WHERE EXISTS (
			SELECT 1 FROM mcp_server_secrets AS c
			WHERE c.owner_id = mcp_servers.owner_id AND c.name = mcp_servers.name
		)`).Error; err != nil {
		return err
	}
	return db.Exec("DROP TABLE IF EXISTS " + dialect.Quote("mcp_server_secrets")).Error
}

func migrateUserPreferences(db *gorm.DB, dialect schema.Dialect) error {
	if err := ensureCompactColumns(db, dialect, "users", []schema.Column{
		{Name: "sandbox_policy", Kind: schema.KindText, Size: 191},
		{Name: "composer_model", Kind: schema.KindText, Size: 191},
		{Name: "composer_permission", Kind: schema.KindText, Size: 191},
		{Name: "composer_thinking", Kind: schema.KindText, Size: 191},
	}); err != nil {
		return err
	}
	hasSandbox, err := tableExists(db, "sandbox_settings")
	if err != nil {
		return err
	}
	if hasSandbox {
		if err := db.Exec(`UPDATE users
			SET sandbox_policy = (SELECT s.policy FROM sandbox_settings AS s WHERE s.owner_id = users.id)
			WHERE EXISTS (SELECT 1 FROM sandbox_settings AS s WHERE s.owner_id = users.id)`).Error; err != nil {
			return err
		}
		if err := db.Exec("DROP TABLE IF EXISTS " + dialect.Quote("sandbox_settings")).Error; err != nil {
			return err
		}
	}
	hasComposer, err := tableExists(db, "composer_defaults")
	if err != nil {
		return err
	}
	if hasComposer {
		if err := db.Exec(`UPDATE users
			SET composer_model = (SELECT d.model FROM composer_defaults AS d WHERE d.owner_id = users.id),
				composer_permission = (SELECT d.permission FROM composer_defaults AS d WHERE d.owner_id = users.id),
				composer_thinking = (SELECT d.thinking FROM composer_defaults AS d WHERE d.owner_id = users.id)
			WHERE EXISTS (SELECT 1 FROM composer_defaults AS d WHERE d.owner_id = users.id)`).Error; err != nil {
			return err
		}
		if err := db.Exec("DROP TABLE IF EXISTS " + dialect.Quote("composer_defaults")).Error; err != nil {
			return err
		}
	}
	return nil
}

func backfillDefaultProjects(db *gorm.DB) error {
	return db.Exec(`INSERT INTO projects (id, owner_id, name)
		SELECT '', u.id, '' FROM users AS u
		WHERE NOT EXISTS (SELECT 1 FROM projects AS p WHERE p.owner_id = u.id AND p.id = '')`).Error
}

func backfillAndDropProjectExtensions(db *gorm.DB, dialect schema.Dialect) error {
	hasSandbox, err := tableExists(db, "project_sandbox_settings")
	if err != nil {
		return err
	}
	if hasSandbox {
		if err := db.Exec(`UPDATE projects
			SET ssh_server_id = (SELECT s.ssh_server_id FROM project_sandbox_settings AS s
					WHERE s.owner_id = projects.owner_id AND s.project_id = projects.id),
				sandbox_provider = (SELECT s.provider FROM project_sandbox_settings AS s
					WHERE s.owner_id = projects.owner_id AND s.project_id = projects.id),
				sandbox_template = (SELECT s.template FROM project_sandbox_settings AS s
					WHERE s.owner_id = projects.owner_id AND s.project_id = projects.id),
				sandbox_timeout_seconds = (SELECT s.timeout_seconds FROM project_sandbox_settings AS s
					WHERE s.owner_id = projects.owner_id AND s.project_id = projects.id),
				sandbox_on_timeout = (SELECT s.on_timeout FROM project_sandbox_settings AS s
					WHERE s.owner_id = projects.owner_id AND s.project_id = projects.id)
			WHERE EXISTS (SELECT 1 FROM project_sandbox_settings AS s
				WHERE s.owner_id = projects.owner_id AND s.project_id = projects.id)`).Error; err != nil {
			return err
		}
		if err := db.Exec("DROP TABLE IF EXISTS " + dialect.Quote("project_sandbox_settings")).Error; err != nil {
			return err
		}
	}
	hasRoots, err := tableExists(db, "project_workspace_roots")
	if err != nil {
		return err
	}
	if hasRoots {
		if err := db.Exec(`UPDATE projects
			SET workspace_root = (SELECT r.root FROM project_workspace_roots AS r
				WHERE r.owner_id = projects.owner_id AND r.project_id = projects.id)
			WHERE EXISTS (SELECT 1 FROM project_workspace_roots AS r
				WHERE r.owner_id = projects.owner_id AND r.project_id = projects.id)`).Error; err != nil {
			return err
		}
		if err := db.Exec("DROP TABLE IF EXISTS " + dialect.Quote("project_workspace_roots")).Error; err != nil {
			return err
		}
	}
	return nil
}

func ensureCompactColumns(db *gorm.DB, dialect schema.Dialect, table string, columns []schema.Column) error {
	existing, err := oidcMigrationColumns(db, table)
	if err != nil {
		return err
	}
	quotedTable := dialect.Quote(table)
	for _, column := range columns {
		if slices.Contains(existing, column.Name) {
			continue
		}
		statement := "ALTER TABLE " + quotedTable + " ADD COLUMN " + dialect.Quote(column.Name) + " " + dialect.ColumnType(column)
		if err := db.Exec(statement).Error; err != nil {
			return err
		}
	}
	return nil
}

var compactProjectColumns = []schema.Column{
	{Name: "ssh_server_id", Kind: schema.KindText, Size: 191},
	{Name: "sandbox_provider", Kind: schema.KindText, Size: 191},
	{Name: "sandbox_template", Kind: schema.KindText, Size: 191},
	{Name: "sandbox_timeout_seconds", Kind: schema.KindInteger},
	{Name: "sandbox_on_timeout", Kind: schema.KindText, Size: 191},
	{Name: "workspace_root", Kind: schema.KindLongText},
}

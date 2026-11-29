package sqlstore

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

const mysqlRevisionOwnerExists = "EXISTS (SELECT 1 FROM users WHERE id = %s.owner_id)"

const mysqlRevisionBump = `INSERT INTO session_list_revisions (owner_id, revision) %s
	ON DUPLICATE KEY UPDATE revision = revision + 1`

type revisionTrigger struct {
	table   string
	columns []string
	insert  string
	delete  string
	update  string
}

func revisionTriggers() []revisionTrigger {
	return []revisionTrigger{
		{
			table:   "agent_sessions",
			columns: []string{"owner_id", "project_id", "id", "title", "custom_title", "turn_count", "updated_at", "pinned", "read_through", "archived_at"},
		},
		{
			table:   "projects",
			columns: []string{"owner_id", "id", "name"},
		},
		{
			table:   "runs",
			columns: []string{"owner_id", "session_id", "status"},
			insert:  "NEW.status IN ('QUEUED','RUNNING')",
			delete:  "OLD.status IN ('QUEUED','RUNNING')",
			update: `(NEW.status IN ('QUEUED','RUNNING')) <> (OLD.status IN ('QUEUED','RUNNING'))
				OR ((NEW.status IN ('QUEUED','RUNNING') OR OLD.status IN ('QUEUED','RUNNING'))
					AND (NOT (NEW.owner_id <=> OLD.owner_id) OR NOT (NEW.session_id <=> OLD.session_id)))`,
		},
	}
}

func changedColumns(columns []string) string {
	checks := make([]string, 0, len(columns))
	for _, column := range columns {
		checks = append(checks, fmt.Sprintf("NOT (NEW.%[1]s <=> OLD.%[1]s)", column))
	}
	return strings.Join(checks, " OR ")
}

func installMySQLRevisionTriggers(db *gorm.DB) error {
	for _, trigger := range revisionTriggers() {
		for _, operation := range []struct {
			suffix string
			event  string
			when   string
			owners []string
		}{
			{"insert", "INSERT", trigger.insert, []string{"NEW"}},
			{"delete", "DELETE", trigger.delete, []string{"OLD"}},
			{"update", "UPDATE", trigger.update, []string{"NEW", "OLD"}},
		} {
			body := revisionTriggerBody(trigger, operation.suffix, operation.owners)
			name := fmt.Sprintf("session_list_%s_%s", trigger.table, operation.suffix)
			if err := db.Exec("DROP TRIGGER IF EXISTS " + name).Error; err != nil {
				return err
			}
			statement := fmt.Sprintf("CREATE TRIGGER %s AFTER %s ON %s FOR EACH ROW BEGIN%s\nEND",
				name, operation.event, trigger.table, body)
			if err := db.Exec(statement).Error; err != nil {
				return fmt.Errorf("%w: %s", err, statement)
			}
		}
	}
	return nil
}

func revisionTriggerBody(trigger revisionTrigger, operation string, owners []string) string {
	body := ""
	for _, owner := range owners {
		var predicates []string
		switch {
		case operation == "delete":
			predicates = append(predicates, fmt.Sprintf(mysqlRevisionOwnerExists, owner))
		case trigger.table == "runs":
			predicates = append(predicates, owner+".owner_id IS NOT NULL")
		}
		if operation == "update" && owner == "OLD" {
			predicates = append(predicates, "NOT (NEW.owner_id <=> OLD.owner_id)")
		}
		values := fmt.Sprintf("VALUES (%s.owner_id, 1)", owner)
		if len(predicates) != 0 {
			values = fmt.Sprintf("SELECT %s.owner_id, 1 FROM DUAL WHERE %s", owner, strings.Join(predicates, " AND "))
		}
		body += "\n\t\t" + fmt.Sprintf(mysqlRevisionBump, values) + ";"
	}
	indented := strings.ReplaceAll(body, "\n\t\t", "\n\t\t\t")
	if operation == "update" {
		condition := trigger.update
		if trigger.table != "runs" {
			condition = changedColumns(trigger.columns)
		}
		return "\n\t\tIF " + condition + " THEN" + indented + "\n\t\tEND IF;"
	}
	if trigger.table != "runs" {
		return indented
	}
	condition := trigger.insert
	if operation == "delete" {
		condition = trigger.delete
	}
	return "\n\t\tIF " + condition + " THEN" + indented + "\n\t\tEND IF;"
}

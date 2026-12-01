package sqlstore

import (
	"fmt"
	"strings"
)

const revisionOwnerExistsSQL = "EXISTS (SELECT 1 FROM users WHERE id = %s.owner_id)"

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
			table: "agent_sessions",
			columns: []string{
				"owner_id", "project_id", "id", "title", "custom_title", "turn_count",
				"updated_at", "pinned", "read_through", "archived_at",
			},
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
					AND (NOT (NEW.owner_id %s OLD.owner_id) OR NOT (NEW.session_id %s OLD.session_id)))`,
		},
	}
}

type revisionOperation struct {
	suffix, event, when string
	owners              []string
}

func (trigger revisionTrigger) operations(equality, changedColumn string) []revisionOperation {
	return []revisionOperation{
		{"insert", "INSERT", trigger.insert, []string{"NEW"}},
		{"delete", "DELETE", trigger.delete, []string{"OLD"}},
		{"update", "UPDATE", trigger.updateCondition(equality, changedColumn), []string{"NEW", "OLD"}},
	}
}

func (trigger revisionTrigger) updateCondition(equality, changedColumn string) string {
	if trigger.update != "" {
		return fmt.Sprintf(trigger.update, equality, equality)
	}
	checks := make([]string, 0, len(trigger.columns))
	for _, column := range trigger.columns {
		checks = append(checks, fmt.Sprintf(changedColumn, column))
	}
	return strings.Join(checks, " OR ")
}

func (op revisionOperation) ownerValues(table, owner, ownerChanged, from string) string {
	var predicates []string
	switch {
	case op.suffix == "delete":
		// Account cascades must not recreate a deleted owner's revision.
		predicates = append(predicates, fmt.Sprintf(revisionOwnerExistsSQL, owner))
	case table == "runs":
		// Unowned legacy runs have no session or revision.
		predicates = append(predicates, owner+".owner_id IS NOT NULL")
	}
	if op.suffix == "update" && owner == "OLD" {
		predicates = append(predicates, ownerChanged)
	}
	if len(predicates) == 0 {
		return "VALUES (" + owner + ".owner_id, 1)"
	}
	return "SELECT " + owner + ".owner_id, 1" + from + " WHERE " + strings.Join(predicates, " AND ")
}

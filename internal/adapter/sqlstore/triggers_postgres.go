package sqlstore

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

const postgresRevisionBump = `INSERT INTO session_list_revisions (owner_id, revision) %s
	ON CONFLICT (owner_id) DO UPDATE SET revision = session_list_revisions.revision + 1`

func installPostgresRevisionTriggers(db *gorm.DB) error {
	for _, trigger := range revisionTriggers() {
		for _, operation := range []struct {
			suffix string
			event  string
			owners []string
		}{
			{"insert", "INSERT", []string{"NEW"}},
			{"delete", "DELETE", []string{"OLD"}},
			{"update", "UPDATE", []string{"NEW", "OLD"}},
		} {
			name := fmt.Sprintf("session_list_%s_%s", trigger.table, operation.suffix)
			body := postgresTriggerBody(trigger, operation.suffix, operation.owners)
			function := "CREATE OR REPLACE FUNCTION " + name + "() RETURNS trigger AS $$\nBEGIN" + body +
				"\n\tRETURN NEW;\nEND;\n$$ LANGUAGE plpgsql"
			if err := db.Exec(function).Error; err != nil {
				return fmt.Errorf("%w: %s", err, function)
			}
			if err := db.Exec("DROP TRIGGER IF EXISTS " + name + " ON " + trigger.table).Error; err != nil {
				return err
			}
			statement := fmt.Sprintf("CREATE TRIGGER %s AFTER %s ON %s FOR EACH ROW EXECUTE FUNCTION %s()",
				name, operation.event, trigger.table, name)
			if err := db.Exec(statement).Error; err != nil {
				return fmt.Errorf("%w: %s", err, statement)
			}
		}
	}
	return nil
}

func postgresTriggerBody(trigger revisionTrigger, operation string, owners []string) string {
	body := ""
	for _, owner := range owners {
		var predicates []string
		switch {
		case operation == "delete":
			predicates = append(predicates, fmt.Sprintf(revisionOwnerExistsSQL, owner))
		case trigger.table == "runs":
			predicates = append(predicates, owner+".owner_id IS NOT NULL")
		}
		if operation == "update" && owner == "OLD" {
			predicates = append(predicates, "NEW.owner_id IS DISTINCT FROM OLD.owner_id")
		}
		values := fmt.Sprintf("VALUES (%s.owner_id, 1)", owner)
		if len(predicates) != 0 {
			values = fmt.Sprintf("SELECT %s.owner_id, 1 WHERE %s", owner, strings.Join(predicates, " AND "))
		}
		body += "\n\t\t" + fmt.Sprintf(postgresRevisionBump, values) + ";"
	}
	indented := strings.ReplaceAll(body, "\n\t\t", "\n\t\t\t")
	condition := fmt.Sprintf(trigger.update, "IS NOT DISTINCT FROM", "IS NOT DISTINCT FROM")
	if trigger.table != "runs" {
		condition = postgresChangedColumns(trigger.columns)
	}
	if operation != "update" && trigger.table == "runs" {
		condition = trigger.insert
		if operation == "delete" {
			condition = trigger.delete
		}
	}
	if operation == "update" || trigger.table == "runs" {
		return "\n\tIF " + condition + " THEN" + indented + "\n\tEND IF;"
	}
	return indented
}

func postgresChangedColumns(columns []string) string {
	checks := make([]string, 0, len(columns))
	for _, column := range columns {
		checks = append(checks, fmt.Sprintf("NEW.%[1]s IS DISTINCT FROM OLD.%[1]s", column))
	}
	return strings.Join(checks, " OR ")
}

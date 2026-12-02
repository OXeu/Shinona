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
		for _, operation := range trigger.operations("IS NOT DISTINCT FROM", "NEW.%[1]s IS DISTINCT FROM OLD.%[1]s") {
			name := fmt.Sprintf("session_list_%s_%s", trigger.table, operation.suffix)
			body := postgresTriggerBody(trigger.table, operation)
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

func postgresTriggerBody(table string, operation revisionOperation) string {
	var body strings.Builder
	for _, owner := range operation.owners {
		values := operation.ownerValues(table, owner, "NEW.owner_id IS DISTINCT FROM OLD.owner_id", "")
		body.WriteString("\n\t\t\t" + fmt.Sprintf(postgresRevisionBump, values) + ";")
	}
	if operation.when != "" {
		return "\n\tIF " + operation.when + " THEN" + body.String() + "\n\tEND IF;"
	}
	return body.String()
}

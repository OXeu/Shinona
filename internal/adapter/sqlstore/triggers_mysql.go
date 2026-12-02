package sqlstore

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

const mysqlRevisionBump = `INSERT INTO session_list_revisions (owner_id, revision) %s
	ON DUPLICATE KEY UPDATE revision = revision + 1`

func installMySQLRevisionTriggers(db *gorm.DB) error {
	for _, trigger := range revisionTriggers() {
		for _, operation := range trigger.operations("<=>", "NOT (NEW.%[1]s <=> OLD.%[1]s)") {
			body := mysqlTriggerBody(trigger.table, operation)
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

func mysqlTriggerBody(table string, operation revisionOperation) string {
	var body strings.Builder
	for _, owner := range operation.owners {
		values := operation.ownerValues(table, owner, "NOT (NEW.owner_id <=> OLD.owner_id)", " FROM DUAL")
		body.WriteString("\n\t\t\t" + fmt.Sprintf(mysqlRevisionBump, values) + ";")
	}
	if operation.when != "" {
		return "\n\t\tIF " + operation.when + " THEN" + body.String() + "\n\t\tEND IF;"
	}
	return body.String()
}

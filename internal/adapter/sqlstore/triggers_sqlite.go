//go:build !nosqlite

package sqlstore

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

func installSessionListRevisionTriggers(db *gorm.DB) error {
	for _, trigger := range revisionTriggers() {
		for _, operation := range trigger.operations("IS", "NEW.%[1]s IS NOT OLD.%[1]s") {
			name := fmt.Sprintf("session_list_%s_%s", trigger.table, operation.suffix)
			if err := db.Exec("DROP TRIGGER IF EXISTS " + name).Error; err != nil {
				return err
			}
			if err := db.Exec(sqliteRevisionTrigger(name, trigger, operation)).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func sqliteRevisionTrigger(name string, trigger revisionTrigger, operation revisionOperation) string {
	event := operation.event
	if operation.suffix == "update" {
		event += " OF " + strings.Join(trigger.columns, ", ")
	}
	when := ""
	if operation.when != "" {
		when = " WHEN " + operation.when
	}
	var changes strings.Builder
	for _, owner := range operation.owners {
		values := operation.ownerValues(trigger.table, owner, "NEW.owner_id IS NOT OLD.owner_id", "")
		changes.WriteString("INSERT INTO session_list_revisions (owner_id, revision) " + values +
			" ON CONFLICT(owner_id) DO UPDATE SET revision = revision + 1; ")
	}
	return fmt.Sprintf("CREATE TRIGGER %s AFTER %s ON %s%s BEGIN %sEND", name, event, trigger.table, when, changes.String())
}

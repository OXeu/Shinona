package sqlstore

import (
	_ "embed"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

//go:embed schema_mysql.sql
var mysqlSchemaSQL string

const mysqlSchemaSeparator = ";\n"

func initializeMySQLSchema(db *gorm.DB) error {
	for _, statement := range mysqlSchemaStatements() {
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("%w: %s", err, strings.SplitN(statement, "\n", 2)[0])
		}
	}
	return installMySQLRevisionTriggers(db)
}

func mysqlSchemaStatements() []string {
	var statements []string
	for _, statement := range strings.Split(mysqlSchemaSQL, mysqlSchemaSeparator) {
		statement = strings.TrimSpace(statement)
		if statement == "" {
			continue
		}
		statements = append(statements, statement)
	}
	return statements
}

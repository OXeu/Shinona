//go:build !nosqlite

package sqlstore

import (
	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

func testSchemaDialect(db *gorm.DB) schema.Dialect {
	switch engineOf(db) {
	case engineMySQL:
		return schema.MySQL{}
	case enginePostgres:
		return schema.Postgres{}
	default:
		return schema.SQLite{}
	}
}

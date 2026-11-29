package sqlstore

import (
	"errors"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/mattn/go-sqlite3"
	"gorm.io/gorm"
)

const (
	engineSQLite = "sqlite"
	engineMySQL  = "mysql"
)

func engineOf(db *gorm.DB) string {
	dialector := db.Dialector
	return dialector.Name()
}

func jsonText(db *gorm.DB, column string) string {
	if engineOf(db) == engineMySQL {
		return "JSON_UNQUOTE(JSON_EXTRACT(" + column + ", ?))"
	}
	return "json_extract(" + column + ", ?)"
}

func jsonArrayLength(db *gorm.DB, column string) string {
	if engineOf(db) == engineMySQL {
		return "JSON_LENGTH(" + column + ", ?)"
	}
	return "json_array_length(" + column + ", ?)"
}

func foreignKeyViolation(db *gorm.DB, err error) bool {
	if err == nil {
		return false
	}
	if engineOf(db) == engineMySQL {
		var mysqlErr *mysqldriver.MySQLError
		return errors.As(err, &mysqlErr) && mysqlErr.Number == errMySQLNoReferencedRow
	}
	sqliteErr, ok := errors.AsType[sqlite3.Error](err)
	return ok && sqliteErr.ExtendedCode == sqlite3.ErrConstraintForeignKey
}

const errMySQLNoReferencedRow = 1452

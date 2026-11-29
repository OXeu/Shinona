package sqlstore

import (
	"context"
	"errors"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/mattn/go-sqlite3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	engineSQLite = "sqlite"
	engineMySQL  = "mysql"
)

func engineOf(db *gorm.DB) string {
	dialector := db.Dialector
	return dialector.Name()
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

func lockRows(db *gorm.DB) *gorm.DB {
	if engineOf(db) == engineMySQL {
		return db.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	return db
}

const transactionAttempts = 3

func retryableConflict(err error) bool {
	var mysqlErr *mysqldriver.MySQLError
	if !errors.As(err, &mysqlErr) {
		return false
	}
	switch mysqlErr.Number {
	case 1020, 1205, 1213:
		return true
	}
	return false
}

func (p pools) transaction(ctx context.Context, apply func(*gorm.DB) error) error {
	attempts := 1
	if engineOf(p.db) == engineMySQL {
		attempts = transactionAttempts
	}
	var err error
	for range attempts {
		err = p.db.WithContext(ctx).Transaction(apply)
		if !retryableConflict(err) {
			return err
		}
	}
	return err
}

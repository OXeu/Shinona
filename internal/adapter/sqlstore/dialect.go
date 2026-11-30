package sqlstore

import (
	"context"
	"database/sql"
	"errors"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	engineSQLite   = "sqlite"
	engineMySQL    = "mysql"
	enginePostgres = "postgres"
)

func engineOf(db *gorm.DB) string {
	dialector := db.Dialector
	return dialector.Name()
}

func foreignKeyViolation(db *gorm.DB, err error) bool {
	if err == nil {
		return false
	}
	switch engineOf(db) {
	case engineMySQL:
		var mysqlErr *mysqldriver.MySQLError
		return errors.As(err, &mysqlErr) && (mysqlErr.Number == errMySQLNoReferencedRow || mysqlErr.Number == errMySQLRowIsReferenced)
	case enginePostgres:
		var postgresErr *pgconn.PgError
		return errors.As(err, &postgresErr) && postgresErr.Code == errPostgresForeignKey
	default:
		return sqliteForeignKeyViolation(err)
	}
}

const errMySQLNoReferencedRow = 1452

const errMySQLRowIsReferenced = 1451

const errPostgresForeignKey = "23503"

func lockRows(db *gorm.DB) *gorm.DB {
	if engineOf(db) != engineSQLite {
		return db.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	return db
}

const transactionAttempts = 3

func retryableConflict(err error) bool {
	var mysqlErr *mysqldriver.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1020, 1205, 1213:
			return true
		}
	}
	var postgresErr *pgconn.PgError
	if errors.As(err, &postgresErr) {
		switch postgresErr.Code {
		case "40001", "40P01":
			return true
		}
	}
	return false
}

func (p pools) transaction(ctx context.Context, apply func(*gorm.DB) error, options ...*sql.TxOptions) error {
	attempts := 1
	if engineOf(p.db) != engineSQLite {
		attempts = transactionAttempts
	}
	var err error
	for range attempts {
		err = p.db.WithContext(ctx).Transaction(apply, options...)
		if !retryableConflict(err) {
			return err
		}
	}
	return err
}

func uniqueViolation(err error) bool {
	if mysqlErr, ok := errors.AsType[*mysqldriver.MySQLError](err); ok {
		return mysqlErr.Number == 1062
	}
	if postgresErr, ok := errors.AsType[*pgconn.PgError](err); ok {
		return postgresErr.Code == "23505"
	}
	return sqliteUniqueViolation(err)
}

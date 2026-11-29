//go:build !nosqlite

package sqlstore

import (
	"errors"

	"github.com/mattn/go-sqlite3"
)

func sqliteForeignKeyViolation(err error) bool {
	sqliteErr, ok := errors.AsType[sqlite3.Error](err)
	return ok && sqliteErr.ExtendedCode == sqlite3.ErrConstraintForeignKey
}

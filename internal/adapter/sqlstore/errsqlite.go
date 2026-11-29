//go:build nosqlite

package sqlstore

import "errors"

var errSQLiteUnavailable = errors.New(
	"this build has no SQLite driver; set SHINONA_DATABASE to a MySQL or PostgreSQL URL")

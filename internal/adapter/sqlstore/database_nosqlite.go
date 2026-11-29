//go:build nosqlite

package sqlstore

import "context"

// openSQLite reports that this build has no SQLite driver, so a path DSN is a
// configuration error rather than a silent fallback.
func openSQLite(context.Context, string, Config) (*Database, error) {
	return nil, errSQLiteUnavailable
}

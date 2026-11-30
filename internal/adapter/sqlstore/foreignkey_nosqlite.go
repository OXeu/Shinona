//go:build nosqlite

package sqlstore

// sqliteForeignKeyViolation is false without the sqlite tag, because no SQLite
// connection can exist in this build.
func sqliteForeignKeyViolation(error) bool { return false }

func sqliteUniqueViolation(error) bool { return false }

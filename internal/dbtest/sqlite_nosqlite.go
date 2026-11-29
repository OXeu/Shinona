//go:build nosqlite

package dbtest

// sqliteEngineAvailable reports whether this build links the SQLite driver.
func sqliteEngineAvailable() bool { return false }

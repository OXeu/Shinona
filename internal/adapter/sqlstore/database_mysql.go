package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	gormschema "gorm.io/gorm/schema"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
)

const mysqlScheme = "mysql://"

const mysqlDateTimePrecision = 6

const mysqlStringSize = 191

func isMySQLDSN(dsn string) bool {
	return strings.HasPrefix(dsn, mysqlScheme)
}

func mysqlDriverDSN(dsn string) (string, error) {
	parsed, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("SHINONA_DATABASE is not a valid MySQL URL: %w", err)
	}
	if parsed.Host == "" || strings.TrimPrefix(parsed.Path, "/") == "" {
		return "", errors.New("SHINONA_DATABASE must name the MySQL host and database")
	}
	options, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		return "", fmt.Errorf("invalid MySQL URL options: %w", err)
	}
	for key, values := range options {
		options.Set(key, values[0])
	}
	for key, value := range map[string]string{"parseTime": "true", "interpolateParams": "true", "collation": "utf8mb4_bin"} {
		if !options.Has(key) {
			options.Set(key, value)
		}
	}
	config := mysqldriver.NewConfig()
	config.Net = "tcp"
	config.Addr = parsed.Host
	config.DBName = strings.TrimPrefix(parsed.Path, "/")
	if parsed.User != nil {
		config.User = parsed.User.Username()
		if password, ok := parsed.User.Password(); ok {
			config.Passwd = password
		}
	}
	// Let the driver distinguish DSN fields from connection session variables.
	config, err = mysqldriver.ParseDSN(config.FormatDSN() + "?" + options.Encode())
	if err != nil {
		return "", fmt.Errorf("invalid MySQL driver options: %w", err)
	}
	if config.InterpolateParams {
		for charset := range strings.SplitSeq(config.Params["charset"], ",") {
			switch strings.ToLower(strings.TrimSpace(charset)) {
			case "big5", "cp932", "gb2312", "gbk", "sjis":
				return "", fmt.Errorf("MySQL charset %q requires interpolateParams=false", charset)
			}
		}
	}
	return config.FormatDSN(), nil
}

func openMySQL(ctx context.Context, dsn string, storeConfig Config) (*Database, error) {
	driverDSN, err := mysqlDriverDSN(dsn)
	if err != nil {
		return nil, err
	}
	pool, err := sql.Open("mysql", driverDSN)
	if err != nil {
		return nil, err
	}
	configureNetworkPool(pool, storeConfig.ReadConnections)
	precision := mysqlDateTimePrecision
	db, err := gorm.Open(mysql.New(mysql.Config{
		Conn: pool, DefaultStringSize: mysqlStringSize, DefaultDatetimePrecision: &precision,
	}), &gorm.Config{
		Logger:                 timingLogger{name: engineMySQL, Interface: logger.Default.LogMode(logger.Silent)},
		SkipDefaultTransaction: true,
	})
	if err != nil {
		return nil, errors.Join(err, pool.Close())
	}
	if err := registerMySQLTimeTruncation(db); err != nil {
		return nil, errors.Join(err, closeDB(db))
	}
	if err := migrateMySQL(db.WithContext(ctx)); err != nil {
		return nil, errors.Join(err, closeDB(db))
	}
	return newDatabase(db, db, storeConfig.TranscriptCacheBytes), nil
}

var mysqlMigrations = []func(*gorm.DB) error{initializeMySQLSchema, migrateMySQLOIDCOnly, migrateMySQLCompactSchema,
	func(db *gorm.DB) error { return migrateStepRuntimeSchema(db, schema.MySQL{}) },
	func(db *gorm.DB) error {
		return ensureCompactColumns(db, schema.MySQL{}, "runs", schema.RunCheckpointColumns)
	},
	func(db *gorm.DB) error { return migrateNetworkStoredBytes(db, schema.MySQL{}) },
	func(db *gorm.DB) error { return migratePinAgentTables(db, schema.MySQL{}) },
	func(db *gorm.DB) error { return migratePinAgentTargetTables(db, schema.MySQL{}) },
	func(db *gorm.DB) error { return migrateAutomationTables(db, schema.MySQL{}) },
	func(db *gorm.DB) error { return migrateArtifactTables(db, schema.MySQL{}) },
	func(db *gorm.DB) error { return migrateSnapshotTables(db, schema.MySQL{}) },
	func(db *gorm.DB) error { return migrateChatOpsTables(db, schema.MySQL{}) },
}

const mysqlMigrationTable = `CREATE TABLE IF NOT EXISTS schema_migrations (
	version INT NOT NULL PRIMARY KEY,
	applied_at DATETIME(6) NOT NULL
)`

func migrateMySQL(db *gorm.DB) error {
	return migrateVersioned(db, mysqlMigrations, mysqlMigrationTable)
}

func registerMySQLTimeTruncation(db *gorm.DB) error {
	if err := db.Callback().Create().Before("gorm:create").Register("sqlstore:mysql-time", truncateMySQLTimes); err != nil {
		return err
	}
	return db.Callback().Update().Before("gorm:update").Register("sqlstore:mysql-time", truncateMySQLTimes)
}

func truncateMySQLTimes(db *gorm.DB) {
	statement := db.Statement
	if statement == nil || engineOf(db) != engineMySQL {
		return
	}
	switch values := statement.Dest.(type) {
	case map[string]any:
		truncateMySQLMapTimes(values)
		return
	case []map[string]any:
		for _, row := range values {
			truncateMySQLMapTimes(row)
		}
		return
	}
	if statement.Schema == nil {
		return
	}
	// GORM can set ReflectValue to the model on update. Truncate the actual write destination.
	value := mysqlIndirect(reflect.ValueOf(statement.Dest))
	switch value.Kind() {
	case reflect.Slice, reflect.Array:
		for i := range value.Len() {
			truncateStructTimes(statement, mysqlIndirect(value.Index(i)))
		}
	case reflect.Struct:
		truncateStructTimes(statement, value)
	}
}

func mysqlIndirect(value reflect.Value) reflect.Value {
	for value.Kind() == reflect.Pointer {
		value = value.Elem()
	}
	return value
}

func truncateMySQLMapTimes(values map[string]any) {
	for key, value := range values {
		switch moment := value.(type) {
		case time.Time:
			if !moment.IsZero() {
				values[key] = moment.Truncate(time.Microsecond)
			}
		case *time.Time:
			if moment != nil {
				values[key] = moment.Truncate(time.Microsecond)
			}
		}
	}
}

func truncateStructTimes(statement *gorm.Statement, value reflect.Value) {
	if value.Kind() != reflect.Struct || !value.CanAddr() {
		return
	}
	rowSchema := statement.Schema
	if value.Type() != rowSchema.ModelType {
		destination := &gorm.Statement{DB: statement.DB}
		if err := destination.Parse(value.Addr().Interface()); err != nil {
			_ = statement.AddError(err)
			return
		}
		rowSchema = destination.Schema
	}
	for _, field := range rowSchema.Fields {
		if field.DataType != gormschema.Time || !field.Readable {
			continue
		}
		fieldValue, isZero := field.ValueOf(statement.Context, value)
		if isZero {
			continue
		}
		switch moment := fieldValue.(type) {
		case time.Time:
			_ = statement.AddError(field.Set(statement.Context, value, moment.Truncate(time.Microsecond)))
		case *time.Time:
			_ = statement.AddError(field.Set(statement.Context, value, moment.Truncate(time.Microsecond)))
		}
	}
}

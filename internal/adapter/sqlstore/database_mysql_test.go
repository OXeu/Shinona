package sqlstore

import (
	"reflect"
	"strings"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestMySQLDriverDSN(t *testing.T) {
	for _, test := range []struct {
		name, query, charset string
		interpolate, found   bool
	}{
		{name: "default", interpolate: true},
		{name: "opt out", query: "?interpolateParams=false"},
		{name: "opt in", query: "?interpolateParams=true", interpolate: true},
		{name: "explicit driver defaults", query: "?parseTime=true&collation=utf8mb4_bin", interpolate: true},
		{name: "explicit charset and driver flag", query: "?charset=utf8mb4&clientFoundRows=true",
			charset: "utf8mb4", interpolate: true, found: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			dsn, err := mysqlDriverDSN("mysql://user:password@db.example.test:3306/shinona" + test.query)
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := mysqldriver.ParseDSN(dsn)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.InterpolateParams != test.interpolate || cfg.ClientFoundRows != test.found ||
				cfg.Collation != "utf8mb4_bin" || !cfg.ParseTime {
				t.Errorf("unexpected MySQL driver options: interpolation=%t found-rows=%t collation=%q parse-time=%t",
					cfg.InterpolateParams, cfg.ClientFoundRows, cfg.Collation, cfg.ParseTime)
			}
			wantParams := 0
			if test.charset != "" {
				wantParams = 1
			}
			if len(cfg.Params) != wantParams || cfg.Params["charset"] != test.charset {
				t.Errorf("MySQL session parameters = %v, want only charset %q when explicit", cfg.Params, test.charset)
			}
			for _, flag := range []string{"interpolateParams=", "clientFoundRows=", "collation=", "parseTime=", "charset="} {
				if strings.Count(dsn, flag) > 1 {
					t.Errorf("duplicate MySQL DSN flag %s", flag)
				}
			}
		})
	}
}

func TestMySQLDriverOptions(t *testing.T) {
	const address = "mysql://user:password@db.example.test:3306/shinona"
	dsn, err := mysqlDriverDSN(address + "?loc=Local&readTimeout=3s&writeTimeout=4s&timeout=5s&tls=false&maxAllowedPacket=1024")
	if err != nil {
		t.Fatal(err)
	}
	config, err := mysqldriver.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if config.Loc != time.Local || config.ReadTimeout != 3*time.Second || config.WriteTimeout != 4*time.Second ||
		config.Timeout != 5*time.Second || config.TLSConfig != "false" || config.MaxAllowedPacket != 1024 || len(config.Params) != 0 {
		t.Error("URL driver flags did not configure the driver directly")
	}
	if _, err := mysqlDriverDSN(address + "?charset=sjis"); err == nil {
		t.Error("accepted a character set that cannot be used with interpolation")
	}
}

func TestTruncateMySQLTimesForStructDestinations(t *testing.T) {
	db, err := gorm.Open(mysql.New(mysql.Config{
		DSN:                       "test@tcp(127.0.0.1:3306)/test",
		SkipInitializeWithVersion: true,
	}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })

	stamp := time.Date(2026, 12, 1, 0, 0, 0, 123456789, time.UTC)
	for _, tc := range []struct {
		name    string
		pointer bool
	}{
		{name: "pointer", pointer: true},
		{name: "addressable struct"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := db.Session(&gorm.Session{Context: t.Context()})
			row := struct{ Timestamp time.Time }{Timestamp: stamp}
			tx.Statement.Dest = &row
			tx.Statement.ReflectValue = reflect.ValueOf(&row)
			if !tc.pointer {
				tx.Statement.ReflectValue = tx.Statement.ReflectValue.Elem()
			}
			if err := tx.Statement.Parse(&row); err != nil {
				t.Fatal(err)
			}

			defer func() {
				if recovered := recover(); recovered != nil {
					t.Fatalf("truncateMySQLTimes panicked: %v", recovered)
				}
			}()
			truncateMySQLTimes(tx)
			if want := stamp.Truncate(time.Microsecond); tx.Error != nil || !row.Timestamp.Equal(want) {
				t.Fatalf("timestamp = %s, error = %v, want %s and no error", row.Timestamp, tx.Error, want)
			}
		})
	}
}

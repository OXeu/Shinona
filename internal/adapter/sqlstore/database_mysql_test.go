package sqlstore

import (
	"strings"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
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

package sqlstore

import (
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/OXeu/shinona/internal/adapter/sqlstore/schema"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/dbtest"
)

func TestUpgradePreservesAccountsAndRequiresOIDCSignIn(t *testing.T) {
	ctx := t.Context()
	dsn := dbtest.DSN(t)
	old := openOIDCTestStore(t, dsn)
	identity := testOIDCIdentity("linked")
	if _, err := old.Accounts.OAuthUser(ctx, identity, "linked"); err != nil {
		t.Fatal(err)
	}
	if err := old.db.Create(&userRow{ID: "old-admin", Email: "admin@example.test", Admin: true}).Error; err != nil {
		t.Fatal(err)
	}
	if err := old.db.Create(&projectRow{ID: "project", OwnerID: "old-admin", Name: "Keep me"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := old.db.Create(&loginRow{Key: "legacy-session", OwnerID: "linked", ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := old.Accounts.SaveFlow(ctx, auth.Flow{Key: "legacy-flow", ExpiresAt: time.Now().Add(time.Hour)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	seedOIDCLegacySchema(t, old)
	repo := openOIDCTestStore(t, dsn)
	assertOIDCSchemaMigrated(t, repo)

	legacy, err := repo.Accounts.SessionUser(ctx, "legacy-session", time.Now())
	if err != nil || legacy != nil {
		t.Fatalf("legacy session survived upgrade: %+v, %v", legacy, err)
	}
	if flow, err := repo.Accounts.ConsumeFlow(ctx, "legacy-flow", time.Now()); err != nil || flow != nil {
		t.Fatalf("legacy flow survived upgrade: %+v, %v", flow, err)
	}
	service := auth.New(repo.Accounts, func() string { return uuid.New().String() })
	linked, err := oidcSignIn(t, service, identity)
	if err != nil || linked == nil || linked.ID != "linked" || linked.Admin {
		t.Fatalf("existing identity or privilege changed: %+v, %v", linked, err)
	}
	adminIdentity := testOIDCIdentity("recovered")
	if err := service.BindOIDCUser(ctx, "missing", adminIdentity); !errors.Is(err, auth.ErrAccountMissing) {
		t.Fatalf("missing account binding: %v", err)
	}
	if err := service.BindOIDCUser(ctx, "old-admin", identity); !errors.Is(err, auth.ErrOIDCInUse) {
		t.Fatalf("binding an identity already owned by another account: %v", err)
	}
	if err := service.BindOIDCUser(ctx, "old-admin", adminIdentity); err != nil {
		t.Fatal(err)
	}
	if err := service.BindOIDCUser(ctx, "old-admin", testOIDCIdentity("different")); !errors.Is(err, auth.ErrOIDCBound) {
		t.Fatalf("binding over an existing identity: %v", err)
	}
	admin, err := oidcSignIn(t, service, adminIdentity)
	if err != nil || admin == nil || admin.ID != "old-admin" || !admin.Admin {
		t.Fatalf("recovered admin lost the original account or role: %+v, %v", admin, err)
	}
	var project projectRow
	if err := repo.db.Take(&project, "id = ?", "project").Error; err != nil || project.OwnerID != admin.ID {
		t.Fatalf("project ownership changed: %+v, %v", project, err)
	}
}

func seedOIDCLegacySchema(t *testing.T, old *Database) {
	t.Helper()
	dialect := testSchemaDialect(old.db)
	legacyTables := []schema.Table{
		{
			Name: "instance_setting_values",
			Columns: []schema.Column{
				{Name: "setting_key", Kind: schema.KindText, Size: 191, NotNull: true},
				{Name: "value", Kind: schema.KindLongText, NotNull: true},
			},
			PrimaryKey: []string{"setting_key"},
		},
		{
			Name: "instance_setting_secrets",
			Columns: []schema.Column{
				{Name: "setting_key", Kind: schema.KindText, Size: 191, NotNull: true},
				{Name: "value", Kind: schema.KindLongText, NotNull: true},
			},
			PrimaryKey: []string{"setting_key"},
		},
		{
			Name: "instance_settings_revision",
			Columns: []schema.Column{
				{Name: "id", Kind: schema.KindInteger, NotNull: true},
				{Name: "revision", Kind: schema.KindInteger, NotNull: true},
			},
			PrimaryKey: []string{"id"},
		},
	}
	for _, statement := range schema.Render(legacyTables, dialect) {
		if err := old.db.Exec(statement).Error; err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	for _, statement := range []string{
		"ALTER TABLE users ADD COLUMN login VARCHAR(191)",
		"CREATE UNIQUE INDEX old_login_unique ON users (login)",
		"ALTER TABLE users ADD COLUMN password_hash VARCHAR(191)",
		"UPDATE users SET login = 'admin@example.test', password_hash = 'legacy-hash' WHERE id = 'old-admin'",
		"ALTER TABLE login_sessions ADD COLUMN authenticated_at VARCHAR(191)",
		"ALTER TABLE oauth_flows ADD COLUMN session_key VARCHAR(191)",
		"CREATE TABLE account_email_challenges (id VARCHAR(191) PRIMARY KEY)",
		"INSERT INTO account_email_challenges (id) VALUES ('legacy-challenge')",
		"INSERT INTO instance_setting_values (setting_key, value) VALUES ('mailFrom', 'old@example.test')",
		"INSERT INTO instance_setting_secrets (setting_key, value) VALUES ('mailApiKey', 'old-key')",
		"INSERT INTO instance_settings_revision (id, revision) VALUES (1, 0)",
		"DROP TABLE IF EXISTS instance_state",
		"DROP TABLE IF EXISTS instance_settings",
	} {
		if err := old.db.Exec(statement).Error; err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if engineOf(old.db) == engineSQLite {
		if err := old.db.Exec("PRAGMA user_version = 1").Error; err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := old.db.Exec("DELETE FROM schema_migrations").Error; err != nil {
		t.Fatal(err)
	}
	if err := old.db.Exec("INSERT INTO schema_migrations (version, applied_at) VALUES (1, ?)", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
}

func assertOIDCSchemaMigrated(t *testing.T, repo *Database) {
	t.Helper()
	for _, legacy := range []struct{ table, column string }{
		{"users", "login"},
		{"users", "password_hash"},
		{"login_sessions", "authenticated_at"},
		{"oauth_flows", "session_key"},
	} {
		if repo.db.Migrator().HasColumn(legacy.table, legacy.column) {
			t.Errorf("legacy column remained: %s.%s", legacy.table, legacy.column)
		}
	}
	for _, legacyTable := range []string{
		"account_email_challenges",
		"oidc_bootstrap",
		"instance_setting_values",
		"instance_setting_secrets",
		"instance_settings_revision",
	} {
		if repo.db.Migrator().HasTable(legacyTable) {
			t.Errorf("legacy table remained: %s", legacyTable)
		}
	}
	var count int
	if err := repo.db.Raw("SELECT count(*) FROM instance_settings WHERE setting_key IN ('mailFrom', 'mailApiKey')").
		Row().Scan(&count); err != nil || count != 0 {
		t.Errorf("legacy mail setting remained: %d, %v", count, err)
	}
}

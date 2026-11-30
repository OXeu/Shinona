package sqlstore

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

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
	service := auth.New(repo.Accounts, uuid.NewString)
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
	// Restore the v1 columns and constraints on an initialized database.
	version := "DELETE FROM schema_migrations WHERE version = 2"
	if engineOf(old.db) == engineSQLite {
		version = "PRAGMA user_version = 1"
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
		"DROP TABLE oidc_bootstrap",
		version,
	} {
		if err := old.db.Exec(statement).Error; err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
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
	if repo.db.Migrator().HasTable("account_email_challenges") {
		t.Error("legacy email challenge table remained")
	}
	for _, query := range []string{
		"SELECT count(*) FROM instance_setting_values WHERE setting_key = 'mailFrom'",
		"SELECT count(*) FROM instance_setting_secrets WHERE setting_key = 'mailApiKey'",
	} {
		var count int
		if err := repo.db.Raw(query).Row().Scan(&count); err != nil || count != 0 {
			t.Errorf("legacy setting remained: %s = %d, %v", query, count, err)
		}
	}
}

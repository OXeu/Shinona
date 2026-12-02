package sqlstore

import (
	"errors"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/dbtest"
)

const testOIDCIssuer = "https://oidc.example.test"

func TestFirstOIDCSessionGrantsAdmin(t *testing.T) {
	for _, tc := range []struct {
		name        string
		precreated  string
		first, next string
	}{
		{name: "empty database", first: "alice", next: "bob"},
		{name: "pre-created user signs in first", precreated: "alice", first: "alice", next: "bob"},
		{name: "another user signs in first", precreated: "alice", first: "bob", next: "alice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := openOIDCTestStore(t, dbtest.DSN(t))
			service := auth.New(repo.Accounts, func() string { return uuid.New().String() })
			var reserved auth.User
			if tc.precreated != "" {
				var err error
				reserved, err = service.CreateOIDCUser(t.Context(), testOIDCIdentity(tc.precreated))
				if err != nil || reserved.Admin {
					t.Fatalf("pre-created account: %+v, %v", reserved, err)
				}
			}
			for i, subject := range []string{tc.first, tc.next} {
				user, err := oidcSignIn(t, service, testOIDCIdentity(subject))
				if err != nil || user == nil || user.Admin != (i == 0) {
					t.Fatalf("%s sign-in returned %+v, %v", subject, user, err)
				}
				if subject == tc.precreated && user.ID != reserved.ID {
					t.Fatalf("pre-created account ID changed: %q != %q", user.ID, reserved.ID)
				}
			}
		})
	}
}

func TestConcurrentFirstOIDCSignIns(t *testing.T) {
	for _, subjects := range [][2]string{{"alice", "bob"}, {"alice", "alice"}} {
		t.Run(subjects[0]+"_"+subjects[1], func(t *testing.T) {
			dsn := dbtest.DSN(t)
			stores := []*Database{openOIDCTestStore(t, dsn), openOIDCTestStore(t, dsn)}
			var ready sync.WaitGroup
			ready.Add(len(stores))
			start := make(chan struct{})
			type result struct {
				user *auth.User
				err  error
			}
			results := make(chan result, len(stores))
			for i, store := range stores {
				go func() {
					service := auth.New(store.Accounts, func() string { return uuid.New().String() })
					ready.Done()
					<-start
					user, err := oidcSignIn(t, service, testOIDCIdentity(subjects[i]))
					results <- result{user, err}
				}()
			}
			ready.Wait()
			close(start)
			for range stores {
				got := <-results
				if got.err != nil || got.user == nil {
					t.Fatalf("concurrent sign-in failed: %+v, %v", got.user, got.err)
				}
			}
			page, err := stores[0].Accounts.ListAccounts(t.Context(), "", 0, 10)
			wantedAccounts := int64(2)
			if subjects[0] == subjects[1] {
				wantedAccounts = 1
			}
			if err != nil || page.Total != wantedAccounts {
				t.Fatalf("got %+v, %v, want %d accounts", page, err, wantedAccounts)
			}
			admins := 0
			for _, user := range page.Users {
				if user.Admin {
					admins++
				}
			}
			if admins != 1 {
				t.Fatalf("expected exactly one admin, found %d", admins)
			}
		})
	}
}

func TestFailedOIDCSessionLeavesBootstrapAvailable(t *testing.T) {
	ctx := t.Context()
	repo := openOIDCTestStore(t, dbtest.DSN(t))
	first, next := testOIDCIdentity("alice"), testOIDCIdentity("bob")
	service := auth.New(repo.Accounts, func() string { return uuid.New().String() })
	user, err := service.OAuthUser(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.StartOAuthSession(ctx, user, next); !errors.Is(err, auth.ErrOIDCIdentity) {
		t.Fatalf("wrong identity could start a session: %v", err)
	}

	expiry := time.Now().Add(time.Hour)
	if err := repo.db.Create(&loginRow{Key: "collision", OwnerID: user.ID, ExpiresAt: expiry}).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.Accounts.SaveOAuthSession(ctx, "collision", user.ID, first, expiry); err == nil {
		t.Fatal("duplicate session key was accepted")
	}
	failed, err := service.OAuthUser(ctx, first)
	if err != nil || failed.Admin {
		t.Fatalf("failed session changed privileges: %+v, %v", failed, err)
	}
	admin, err := oidcSignIn(t, service, next)
	if err != nil || admin == nil || !admin.Admin {
		t.Fatalf("next successful session did not claim bootstrap: %+v, %v", admin, err)
	}
	if err := repo.Accounts.SetAdmin(ctx, admin.ID, false); err != nil {
		t.Fatal(err)
	}
	third, err := oidcSignIn(t, service, testOIDCIdentity("carol"))
	if err != nil || third == nil || third.Admin {
		t.Fatalf("bootstrap reopened after revoking admin: %+v, %v", third, err)
	}
}

func openOIDCTestStore(t *testing.T, dsn string) *Database {
	t.Helper()
	store, err := Open(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func testOIDCIdentity(subject string) auth.Identity {
	return auth.Identity{Issuer: testOIDCIssuer, Subject: subject, Email: subject + "@example.test"}
}

func oidcSignIn(t *testing.T, service *auth.Service, identity auth.Identity) (*auth.User, error) {
	t.Helper()
	ctx := t.Context()
	user, err := service.OAuthUser(ctx, identity)
	if err != nil {
		return nil, err
	}
	token, err := service.StartOAuthSession(ctx, user, identity)
	if err != nil {
		return nil, err
	}
	return service.SessionUser(ctx, token)
}

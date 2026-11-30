package main

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/dbtest"
)

func TestCreateOIDCUserCommand(t *testing.T) {
	ctx := t.Context()
	dsn := dbtest.DSN(t)
	t.Setenv("SHINONA_DATABASE", dsn)
	logger := slog.New(slog.DiscardHandler)
	var output bytes.Buffer
	const issuer, subject = "https://issuer.example.test/tenant", "Provider-Subject"
	args := []string{"create-oidc-user", issuer, subject, "  New.User@Example.Test "}
	if err := runCommand(ctx, logger, nil, args, &output); err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSpace(output.String())
	if id == "" || output.String() != id+"\n" {
		t.Fatalf("expected the account ID on stdout, got %q", output.String())
	}

	for _, tc := range []struct {
		name string
		args []string
		want error
	}{
		{"duplicate identity", []string{"create-oidc-user", issuer, subject, "other@example.test"}, auth.ErrOIDCInUse},
		{"insecure issuer", []string{"create-oidc-user", "http://issuer.example.test", subject, "other@example.test"}, auth.ErrOIDCIssuer},
		{"issuer with credentials", []string{"create-oidc-user", "https://x@y.example.test", subject, "other@example.test"}, auth.ErrOIDCIssuer},
		{"issuer with a query", []string{"create-oidc-user", issuer + "?", subject, "other@example.test"}, auth.ErrOIDCIssuer},
		{"issuer with a fragment", []string{"create-oidc-user", issuer + "#", subject, "other@example.test"}, auth.ErrOIDCIssuer},
		{"issuer without a host", []string{"create-oidc-user", "https:///tenant", subject, "other@example.test"}, auth.ErrOIDCIssuer},
		{"missing subject", []string{"create-oidc-user", issuer, " ", "other@example.test"}, auth.ErrOIDCSubject},
		{"invalid email", []string{"create-oidc-user", issuer, subject, "invalid"}, auth.ErrEmail},
		{"display name", []string{"create-oidc-user", issuer, subject, "User <user@example.test>"}, auth.ErrEmail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var result bytes.Buffer
			if err := runCommand(t.Context(), logger, nil, tc.args, &result); !errors.Is(err, tc.want) || result.Len() != 0 {
				t.Fatalf("got %v and %q, want %v and no output", err, result.String(), tc.want)
			}
		})
	}

	repo, err := openDatabase(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	page, err := repo.Accounts.ListAccounts(ctx, "", 0, 10)
	if err != nil || page.Total != 1 {
		t.Fatalf("expected precisely one account: %+v, %v", page, err)
	}
	user := page.Users[0]
	if user.ID != id || user.Email != "new.user@example.test" || user.Admin {
		t.Fatalf("unexpected pre-created account: %+v", user)
	}
	identity := auth.Identity{Issuer: issuer, Subject: subject, Email: "provider@example.test"}
	resolved, err := repo.Accounts.OAuthUser(ctx, identity, "unused")
	if err != nil || resolved.ID != id {
		t.Fatalf("provider sign-in did not resolve the pre-created account: %+v, %v", resolved, err)
	}
}

func TestOIDCCommandUsage(t *testing.T) {
	for _, args := range [][]string{
		{"create-user", "user@example.test"},
		{"create-oidc-user"},
		{"create-oidc-user", "issuer", "subject"},
		{"create-oidc-user", "issuer", "subject", "email", "extra"},
		{"bind-oidc-user", "", "issuer", "subject"},
	} {
		var output bytes.Buffer
		err := runCommand(t.Context(), slog.New(slog.DiscardHandler), nil, args, &output)
		if err == nil || err.Error() != commandUsage || output.Len() != 0 {
			t.Fatalf("invalid command %q returned %v and %q", args, err, output.String())
		}
	}
}

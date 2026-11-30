package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/google/uuid"

	"github.com/OXeu/shinona/internal/auth"
)

const commandUsage = "usage: shinona [create-oidc-user ISSUER SUBJECT EMAIL | bind-oidc-user USER_ID ISSUER SUBJECT | " +
	"adopt-legacy USER_ID | grant-admin USER_ID | revoke-admin USER_ID | scf-step]"

func execute(ctx context.Context, logger *slog.Logger, args []string) error {
	environment, err := readEnvironment(".env")
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return serve(ctx, logger, environment)
	}
	return runCommand(ctx, logger, environment, args, os.Stdout)
}

func runCommand(ctx context.Context, logger *slog.Logger, env environment, args []string, output io.Writer) error {
	if err := validateCommand(args); err != nil {
		return err
	}
	if args[0] == "scf-step" {
		return runSCFStep(ctx, logger, env)
	}

	repository, err := openDatabase(ctx, env)
	if err != nil {
		return err
	}
	defer func() {
		if err := repository.Close(); err != nil {
			logger.Error("close database", "error", err)
		}
	}()

	switch args[0] {
	case "create-oidc-user":
		service := auth.New(repository.Accounts, uuid.NewString)
		identity := auth.Identity{Issuer: args[1], Subject: args[2], Email: args[3]}
		user, err := service.CreateOIDCUser(ctx, identity)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(output, user.ID)
		return err
	case "bind-oidc-user":
		service := auth.New(repository.Accounts, uuid.NewString)
		return service.BindOIDCUser(ctx, args[1], auth.Identity{Issuer: args[2], Subject: args[3]})
	case "grant-admin", "revoke-admin":
		return repository.Accounts.SetAdmin(ctx, args[1], args[0] == "grant-admin")
	default:
		count, err := repository.Conversations.AdoptLegacy(ctx, args[1])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(output, "Imported %d legacy runs.\n", count)
		return err
	}
}

func validateCommand(args []string) error {
	if len(args) == 0 {
		return errors.New(commandUsage)
	}
	switch args[0] {
	case "scf-step":
		if len(args) == 1 {
			return nil
		}
	case "create-oidc-user":
		if len(args) == 4 {
			return nil
		}
	case "bind-oidc-user":
		if len(args) == 4 && strings.TrimSpace(args[1]) != "" {
			return nil
		}
	case "adopt-legacy", "grant-admin", "revoke-admin":
		if len(args) == 2 && strings.TrimSpace(args[1]) != "" {
			return nil
		}
	}
	return errors.New(commandUsage)
}

package auth

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/OXeu/shinona/internal/timing"
)

const (
	MaxAvatarBytes = 512 * 1024
)

var (
	ErrName           = errors.New("enter a nickname of up to 60 characters")
	ErrAvatar         = errors.New("select a PNG, JPEG or WebP image of up to 512 KiB")
	ErrAdminRequired  = errors.New("super administrator access is required")
	ErrAdminSelf      = errors.New("you cannot change your own administrator role or account access")
	ErrAccountMissing = errors.New("account not found")
)

type Avatar struct {
	Version   string
	MediaType string
	Data      []byte
}

type ProfileChange struct {
	Name   string
	Avatar *Avatar // nil keeps the current avatar. An empty avatar restores the provider image.
}

type AccountPage struct {
	Users []User
	Total int64
}

type AccountAccess struct {
	Admin    *bool
	Disabled *bool
}

type AccountRepository interface {
	UpdateProfile(ctx context.Context, owner string, change ProfileChange) (User, error)
	AccountAvatar(ctx context.Context, owner, version string) (*Avatar, error)
	ListAccounts(ctx context.Context, search string, offset, limit int) (AccountPage, error)
	SetAccountAccess(ctx context.Context, actor, target string, access AccountAccess) (User, error)
	DeleteAccount(ctx context.Context, actor, target string) error
}

func (s *Service) UpdateProfile(ctx context.Context, change ProfileChange) (User, error) {
	defer timing.Start(ctx, "account_profile_update")()
	name, err := normalizeName(change.Name)
	if err != nil {
		return User{}, err
	}
	change.Name = name
	if change.Avatar != nil && len(change.Avatar.Data) > 0 {
		change.Avatar.Version = s.newID()
	}
	return s.repo.UpdateProfile(ctx, CurrentUser(ctx).ID, change)
}

func (s *Service) Avatar(ctx context.Context, owner, version string) (*Avatar, error) {
	defer timing.Start(ctx, "account_avatar_load")()
	actor := CurrentUser(ctx)
	if actor.ID != owner && !actor.Admin {
		return nil, ErrAccountMissing
	}
	return s.repo.AccountAvatar(ctx, owner, version)
}

func (s *Service) ListAccounts(ctx context.Context, search string, offset, limit int) (AccountPage, error) {
	defer timing.Start(ctx, "account_admin_list")()
	if !CurrentUser(ctx).Admin {
		return AccountPage{}, ErrAdminRequired
	}
	return s.repo.ListAccounts(ctx, strings.TrimSpace(search), offset, limit)
}

func (s *Service) SetAccountAccess(ctx context.Context, target string, access AccountAccess) (User, error) {
	defer timing.Start(ctx, "account_admin_access")()
	actor, err := managementActor(ctx, target)
	if err != nil {
		return User{}, err
	}
	return s.repo.SetAccountAccess(ctx, actor, target, access)
}

func (s *Service) DeleteAccount(ctx context.Context, target string) error {
	defer timing.Start(ctx, "account_admin_delete")()
	actor, err := managementActor(ctx, target)
	if err != nil {
		return err
	}
	return s.repo.DeleteAccount(ctx, actor, target)
}

func managementActor(ctx context.Context, target string) (string, error) {
	actor := CurrentUser(ctx)
	if !actor.Admin {
		return "", ErrAdminRequired
	}
	if target == actor.ID {
		return "", ErrAdminSelf
	}
	return actor.ID, nil
}

func normalizeName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > 60 || strings.ContainsFunc(name, unicode.IsControl) {
		return "", ErrName
	}
	return name, nil
}

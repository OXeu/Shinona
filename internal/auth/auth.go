// Package auth owns accounts, sign-in sessions, and OAuth login attempts.
package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/OXeu/center-common/httpsession"

	"github.com/OXeu/shinona/internal/timing"
)

const SessionLifetime = 7 * 24 * time.Hour
const FlowLifetime = 10 * time.Minute

type User struct {
	ID            string
	Email         string
	Name          string
	AvatarURL     string
	AvatarVersion string
	Admin         bool
	Disabled      bool
}

type Identity struct {
	Issuer    string
	Subject   string
	Email     string
	Name      string
	AvatarURL string
}

type Flow struct {
	Key       string
	Nonce     string
	Verifier  string
	ExpiresAt time.Time
	Version   string
}

type Repository interface {
	OAuthUser(context.Context, Identity, string) (User, error)
	CreateOIDCUser(context.Context, Identity, string) error
	BindOIDCUser(context.Context, string, Identity) error
	SaveOAuthSession(context.Context, string, string, Identity, time.Time) error
	SessionUser(context.Context, string, time.Time) (*User, error)
	DeleteSession(context.Context, string) error
	SaveFlow(context.Context, Flow, time.Time) error
	ConsumeFlow(context.Context, string, time.Time) (*Flow, error)
}

type Service struct {
	repo     Repository
	accounts AccountRepository
	newID    func() string
}

func New(repo interface {
	Repository
	AccountRepository
}, newID func() string) *Service {
	return &Service{repo: repo, accounts: repo, newID: newID}
}

func (s *Service) OAuthUser(ctx context.Context, identity Identity) (User, error) {
	if identity.Issuer == "" || identity.Subject == "" {
		return User{}, ErrOIDCIdentity
	}
	identity.Name, _ = normalizeName(identity.Name)
	defer timing.Start(ctx, "auth_oauth_account")()
	user, err := s.repo.OAuthUser(ctx, identity, s.newID())
	if err == nil && user.Disabled {
		return User{}, ErrOIDCIdentity
	}
	return user, err
}

func (s *Service) StartOAuthSession(ctx context.Context, user User, identity Identity) (string, error) {
	defer timing.Start(ctx, "auth_session_create")()
	token, err := httpsession.RandomToken(32)
	if err != nil {
		return "", err
	}
	if err := s.repo.SaveOAuthSession(ctx, digest(token), user.ID, identity, time.Now().UTC().Add(SessionLifetime)); err != nil {
		return "", err
	}
	return token, nil
}

func (s *Service) SessionUser(ctx context.Context, token string) (*User, error) {
	if token == "" {
		return nil, nil
	}
	return s.repo.SessionUser(ctx, digest(token), time.Now().UTC())
}

func (s *Service) EndSession(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	defer timing.Start(ctx, "auth_session_delete")()
	return s.repo.DeleteSession(ctx, digest(token))
}

func (s *Service) SaveFlow(ctx context.Context, state, nonce, verifier, version string) error {
	defer timing.Start(ctx, "auth_oauth_begin")()
	now := time.Now().UTC()
	flow := Flow{
		Key: digest(state), Nonce: nonce, Verifier: verifier,
		ExpiresAt: now.Add(FlowLifetime), Version: version,
	}
	return s.repo.SaveFlow(ctx, flow, now)
}

func (s *Service) ConsumeFlow(ctx context.Context, state string) (*Flow, error) {
	defer timing.Start(ctx, "auth_oauth_consume")()
	return s.repo.ConsumeFlow(ctx, digest(state), time.Now().UTC())
}

func digest(value string) string {
	hash := sha256.Sum256([]byte(value))
	return hex.EncodeToString(hash[:])
}

type userKey struct{}

func WithUser(ctx context.Context, user User) context.Context {
	return context.WithValue(ctx, userKey{}, user)
}

func CurrentUser(ctx context.Context) User {
	user, _ := ctx.Value(userKey{}).(User)
	return user
}

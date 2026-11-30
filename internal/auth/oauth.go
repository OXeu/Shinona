package auth

import (
	"context"
	"errors"
	"net/mail"
	"net/url"
	"strings"
)

var (
	ErrOIDCIdentity = errors.New("OIDC identity cannot sign in")
	ErrOIDCIssuer   = errors.New("OIDC issuer must be an HTTPS URL without credentials, a query, or a fragment")
	ErrOIDCSubject  = errors.New("OIDC subject must not be empty")
	ErrOIDCInUse    = errors.New("OIDC issuer and subject are already bound to an account")
	ErrOIDCBound    = errors.New("account already has an OIDC identity")
	ErrEmail        = errors.New("enter a valid email address")
)

func ValidateOIDCIssuer(issuer string) error {
	endpoint, err := url.Parse(issuer)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil ||
		endpoint.ForceQuery || endpoint.RawQuery != "" || strings.Contains(issuer, "#") {
		return ErrOIDCIssuer
	}
	return nil
}

func (s *Service) CreateOIDCUser(ctx context.Context, identity Identity) (User, error) {
	if err := validateOIDCBinding(identity); err != nil {
		return User{}, err
	}
	email := strings.ToLower(strings.TrimSpace(identity.Email))
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email || len(email) > 254 {
		return User{}, ErrEmail
	}
	identity.Email = email
	user := User{ID: s.newID(), Email: email}
	if err := s.repo.CreateOIDCUser(ctx, identity, user.ID); err != nil {
		return User{}, err
	}
	return user, nil
}

func (s *Service) BindOIDCUser(ctx context.Context, id string, identity Identity) error {
	if err := validateOIDCBinding(identity); err != nil {
		return err
	}
	return s.repo.BindOIDCUser(ctx, id, identity)
}

func validateOIDCBinding(identity Identity) error {
	if err := ValidateOIDCIssuer(identity.Issuer); err != nil {
		return err
	}
	if strings.TrimSpace(identity.Subject) == "" {
		return ErrOIDCSubject
	}
	return nil
}

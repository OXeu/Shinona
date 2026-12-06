// Package oidc connects Shinona's sign-in flow to an OpenID Connect provider.
package oidc

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OXeu/center-common/httpsession"
	"github.com/OXeu/center-common/oauth"
	core "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/timing"
)

type Provider struct {
	config    oauth.Config
	common    atomic.Pointer[oauth.Client]
	http      *http.Client
	transport *providerTransport

	compatMu       sync.Mutex
	compatMetadata *providerMetadata
	compatProvider *core.Provider
	compatKeys     *core.RemoteKeySet
}

func New(ctx context.Context, issuer, clientID, secret, redirect string) (*Provider, error) {
	client := httpclient.Public()
	client.Timeout = 10 * time.Second
	return newProvider(ctx, issuer, clientID, secret, redirect, client, checkEndpoint)
}

// NewAllowingPrivate permits operator-configured private HTTPS endpoints.
func NewAllowingPrivate(ctx context.Context, issuer, clientID, secret, redirect string) (*Provider, error) {
	client := httpclient.NoRedirectClient(&http.Client{Transport: httpclient.DirectTransport(30 * time.Second), Timeout: 10 * time.Second})
	return newProvider(ctx, issuer, clientID, secret, redirect, client, checkHTTPS)
}

// NewWithClient allows tests to inject a transport for their identity provider.
func NewWithClient(ctx context.Context, issuer, clientID, secret, redirect string, client *http.Client) (*Provider, error) {
	return newProvider(ctx, issuer, clientID, secret, redirect, client, func(string) error { return nil })
}

func newProvider(
	ctx context.Context, issuer, clientID, secret, redirect string, client *http.Client, validate func(string) error,
) (*Provider, error) {
	if err := validate(issuer); err != nil {
		return nil, err
	}
	issuerURL, err := url.Parse(issuer)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(issuerURL.Hostname(), "github.com") {
		// Center Common treats this issuer as plain OAuth. Shinona requires OIDC.
		return nil, errors.New("issuer does not provide OpenID Connect")
	}
	transport := &providerTransport{
		next: cmp.Or(client.Transport, http.DefaultTransport), issuer: issuer,
		discoveryURL: strings.TrimRight(issuer, "/") + "/.well-known/openid-configuration",
		validate:     validate,
	}
	if issuerPath := strings.Trim(issuerURL.EscapedPath(), "/"); issuerPath != "" {
		transport.alternateDiscoveryURL = issuerURL.Scheme + "://" + issuerURL.Host + "/.well-known/openid-configuration/" + issuerPath
	}
	clientCopy := *client
	clientCopy.Transport = transport
	config := oauth.Config{
		IssuerURL: issuer, ClientID: clientID, ClientSecret: secret, RedirectURL: redirect,
		Scopes: []string{"openid", "email", "profile"},
	}
	common := oauth.New(config, &clientCopy)
	if _, err := common.Metadata(ctx); err != nil {
		return nil, err
	}
	p := &Provider{config: config, http: &clientCopy, transport: transport}
	p.common.Store(common)
	return p, nil
}

func checkEndpoint(raw string) error {
	if err := httpclient.CheckEndpoint(raw); err != nil {
		return err
	}
	target, err := url.Parse(raw)
	if err != nil || target.Scheme != "https" || target.Fragment != "" {
		return errors.New("OIDC endpoints must use HTTPS")
	}
	return nil
}

func checkHTTPS(raw string) error {
	target, err := url.Parse(raw)
	if err != nil || target.Scheme != "https" || target.Hostname() == "" || target.User != nil || target.Fragment != "" {
		return errors.New("OIDC endpoints must use HTTPS without credentials or fragments")
	}
	return nil
}

func (p *Provider) Start(ctx context.Context) (string, oauth.StateCookie, error) {
	redirect, blob, err := p.common.Load().Start(ctx)
	if err != nil {
		return "", oauth.StateCookie{}, err
	}
	state, err := oauth.DecodeState(blob)
	return redirect, state, err
}

func (p *Provider) Exchange(ctx context.Context, code, state string, flow auth.Flow) (auth.Identity, error) {
	defer timing.Start(ctx, "oidc_exchange")()
	common := p.common.Load()
	meta, err := common.Metadata(ctx)
	if err != nil {
		return auth.Identity{}, err
	}
	if meta.JWKSURI == "" {
		// Some issuers publish keys after initial discovery. Refresh before
		// exchanging the one-use authorization code.
		previous := common
		common = oauth.New(p.config, p.http)
		meta, err = common.Metadata(ctx)
		if err != nil {
			return auth.Identity{}, err
		}
		if meta.JWKSURI == "" {
			return auth.Identity{}, errors.New("OIDC discovery is missing jwks_uri")
		}
		p.common.CompareAndSwap(previous, common)
	}
	metadata := p.transport.metadata.Load()
	if metadata == nil || metadata.TokenEndpoint != meta.TokenEndpoint || metadata.JWKSURI != meta.JWKSURI ||
		metadata.UserinfoEndpoint != meta.UserinfoEndpoint {
		return auth.Identity{}, errors.New("OIDC discovery changed during sign-in")
	}
	stateJSON, err := json.Marshal(oauth.StateCookie{State: state, Verifier: flow.Verifier, Nonce: flow.Nonce})
	if err != nil {
		return auth.Identity{}, err
	}
	result := &exchangeResult{tokenEndpoint: meta.TokenEndpoint, userinfoEndpoint: meta.UserinfoEndpoint}
	claims, exchangeErr := common.Finish(
		context.WithValue(ctx, exchangeKey{}, result), code, state, base64.RawURLEncoding.EncodeToString(stateJSON),
	)
	if result.IDToken == "" || result.AccessToken == "" {
		return auth.Identity{}, cmp.Or(exchangeErr, errors.New("OAuth response is missing the ID token"))
	}
	return p.identity(ctx, flow, metadata, claims, result, exchangeErr)
}

// idClaims contains the ID token claims whose policy is specific to Shinona.
type idClaims struct {
	profile
	Email         string   `json:"email"`
	EmailVerified *bool    `json:"email_verified"`
	Audience      audience `json:"aud"`
	Party         string   `json:"azp"`
	Expiry        int64    `json:"exp"`
	NotBefore     int64    `json:"nbf"`
	Nonce         string   `json:"nonce"`
}

type profile struct {
	Subject string `json:"sub"`
	Name    string `json:"name"`
	Picture string `json:"picture"`
}

type audience []string

func (a *audience) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err == nil {
		*a = audience{value}
		return nil
	}
	return json.Unmarshal(data, (*[]string)(a))
}

func (p *Provider) identity(
	ctx context.Context, flow auth.Flow, meta *providerMetadata, common oauth.Claims, result *exchangeResult, exchangeErr error,
) (auth.Identity, error) {
	header, payload, err := tokenParts(result.IDToken)
	if err != nil {
		return auth.Identity{}, err
	}
	// Shared OAuth verifies RSA tokens. Keep verification for the other
	// provider-declared OIDC algorithms and explicitly unverified emails.
	var claims idClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return auth.Identity{}, err
	}
	if !slices.Contains(meta.algorithms(), header) {
		return auth.Identity{}, errors.New("OIDC token uses a signing algorithm the issuer did not advertise")
	}
	emailVerified := claims.EmailVerified != nil && *claims.EmailVerified
	issuer, subject := common.Issuer, common.Sub
	if exchangeErr != nil {
		if _, ok := errors.AsType[*oauth2.RetrieveError](exchangeErr); ok ||
			(isSharedAlgorithm(header) && (claims.EmailVerified == nil || emailVerified)) {
			return auth.Identity{}, exchangeErr
		}
		issuer, subject, err = p.verifyCompatibilityToken(ctx, meta, result.IDToken)
		if err != nil {
			return auth.Identity{}, err
		}
	}
	if err := p.validateClaims(flow, claims, issuer, subject); err != nil {
		return auth.Identity{}, err
	}

	identity := auth.Identity{Issuer: issuer, Subject: subject, Name: claims.Name, AvatarURL: profilePicture(claims.Picture)}
	if emailVerified {
		identity.Email = claims.Email
	}
	if identity.AvatarURL == "" {
		p.fillProfile(ctx, &identity, meta, common.Picture, result, exchangeErr)
	}
	return identity, nil
}

func (p *Provider) verifyCompatibilityToken(ctx context.Context, meta *providerMetadata, raw string) (issuer, subject string, err error) {
	_, keys := p.compatibilityProvider(meta)
	verifier := core.NewVerifier(meta.Issuer, keys,
		&core.Config{ClientID: p.config.ClientID, SupportedSigningAlgs: meta.algorithms()})
	verified, err := verifier.Verify(ctx, raw)
	if err != nil {
		return "", "", err
	}
	return verified.Issuer, verified.Subject, nil
}

func (p *Provider) validateClaims(flow auth.Flow, claims idClaims, issuer, subject string) error {
	now := time.Now()
	if issuer != p.config.IssuerURL || subject == "" || !time.Unix(claims.Expiry, 0).After(now) ||
		time.Unix(claims.NotBefore, 0).After(now.Add(5*time.Minute)) ||
		httpsession.VerifyCSRF(flow.Nonce, claims.Nonce) != nil {
		return auth.ErrOIDCIdentity
	}
	if (len(claims.Audience) > 1 || claims.Party != "") && claims.Party != p.config.ClientID {
		return errors.New("OAuth ID token was issued to a different client")
	}
	return nil
}

func (p *Provider) fillProfile(
	ctx context.Context, identity *auth.Identity, meta *providerMetadata, picture string, result *exchangeResult, exchangeErr error,
) {
	userInfo := result.userinfo
	switch {
	case exchangeErr != nil && meta.UserinfoEndpoint != "":
		userInfo = p.fetchCompatibilityProfile(ctx, meta, result)
	case result.userinfoJWT != "":
		picture = ""
		userInfo = p.verifyProfileJWT(ctx, meta, result.userinfoJWT)
	}
	identity.AvatarURL = picture
	if userInfo.Subject == identity.Subject {
		identity.Name = cmp.Or(identity.Name, userInfo.Name)
		identity.AvatarURL = cmp.Or(picture, profilePicture(userInfo.Picture))
	}
}

func (p *Provider) fetchCompatibilityProfile(ctx context.Context, meta *providerMetadata, result *exchangeResult) profile {
	provider, _ := p.compatibilityProvider(meta)
	token := &oauth2.Token{AccessToken: result.AccessToken, TokenType: result.TokenType}
	info, err := provider.UserInfo(core.ClientContext(ctx, p.http), oauth2.StaticTokenSource(token))
	if err != nil {
		return profile{}
	}
	var userInfo profile
	if err := info.Claims(&userInfo); err != nil {
		return profile{}
	}
	return userInfo
}

func (p *Provider) verifyProfileJWT(ctx context.Context, meta *providerMetadata, raw string) profile {
	_, keys := p.compatibilityProvider(meta)
	payload, err := keys.VerifySignature(ctx, raw)
	if err != nil {
		return profile{}
	}
	var userInfo profile
	if err := json.Unmarshal(payload, &userInfo); err != nil {
		return profile{}
	}
	return userInfo
}

func isSharedAlgorithm(algorithm string) bool {
	return algorithm == "RS256" || algorithm == "RS384" || algorithm == "RS512"
}

func (p *Provider) compatibilityProvider(meta *providerMetadata) (*core.Provider, *core.RemoteKeySet) {
	p.compatMu.Lock()
	defer p.compatMu.Unlock()
	if p.compatMetadata != meta {
		config := core.ProviderConfig{
			IssuerURL: meta.Issuer, JWKSURL: meta.JWKSURI, UserInfoURL: meta.UserinfoEndpoint,
			Algorithms: meta.algorithms(),
		}
		ctx := core.ClientContext(context.Background(), p.http)
		p.compatProvider = config.NewProvider(ctx)
		p.compatKeys = core.NewRemoteKeySet(ctx, meta.JWKSURI)
		p.compatMetadata = meta
	}
	return p.compatProvider, p.compatKeys
}

func tokenParts(raw string) (string, []byte, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return "", nil, errors.New("invalid OIDC token format")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", nil, err
	}
	var header struct {
		Algorithm string `json:"alg"`
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return "", nil, err
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", nil, fmt.Errorf("decode OIDC token claims: %w", err)
	}
	return header.Algorithm, payload, nil
}

func profilePicture(raw string) string {
	image, err := url.Parse(raw)
	if err != nil || image.Hostname() == "" || image.User != nil || (image.Scheme != "https" && image.Scheme != "http") {
		return ""
	}
	return image.String()
}

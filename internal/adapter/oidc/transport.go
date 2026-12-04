package oidc

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"sync/atomic"

	"github.com/OXeu/center-common/oauth"
)

const maxOIDCResponse = 1 << 20

type providerMetadata struct {
	oauth.Discovery
	SigningAlgorithms []string `json:"id_token_signing_alg_values_supported"`
}

func (m *providerMetadata) algorithms() []string {
	if len(m.SigningAlgorithms) == 0 {
		return []string{"RS256"}
	}
	return m.SigningAlgorithms
}

type providerTransport struct {
	next                  http.RoundTripper
	issuer                string
	discoveryURL          string
	alternateDiscoveryURL string
	validate              func(string) error
	metadata              atomic.Pointer[providerMetadata]
}

type exchangeKey struct{}

// An exchange owns this capture. The transport records responses so the
// adapter can enforce Shinona's signed-token policy and preserve profile data.
type exchangeResult struct {
	tokenEndpoint    string
	userinfoEndpoint string
	IDToken          string `json:"id_token"`
	AccessToken      string `json:"access_token"`
	TokenType        string `json:"token_type"`
	userinfo         profile
	userinfoJWT      string
}

func (t *providerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	target := r.URL.String()
	if err := t.validate(target); err != nil {
		return nil, err
	}
	if r.Method == http.MethodGet && r.Header.Get("Authorization") == "" &&
		(target == t.discoveryURL || target == t.alternateDiscoveryURL) {
		return t.discover(r)
	}
	resp, err := t.next.RoundTrip(r)
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp, err
	}
	exchange, _ := r.Context().Value(exchangeKey{}).(*exchangeResult)
	if exchange == nil {
		return resp, nil
	}
	switch {
	case r.Method == http.MethodPost && target == exchange.tokenEndpoint:
		body, err := copyResponseBody(resp)
		if err != nil {
			return nil, err
		}
		if err := exchange.captureToken(resp.Header.Get("Content-Type"), body); err != nil {
			_ = resp.Body.Close()
			return nil, err
		}
	case r.Method == http.MethodGet && target == exchange.userinfoEndpoint:
		body, err := copyResponseBody(resp)
		if err != nil {
			return nil, err
		}
		mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		var userinfo profile
		if mediaType == "application/jwt" {
			exchange.userinfoJWT = string(body)
		} else if json.Unmarshal(body, &userinfo) == nil {
			exchange.userinfo = userinfo
		}
	}
	return resp, nil
}

func (t *providerTransport) discover(r *http.Request) (*http.Response, error) {
	// Keep support for the OpenID Connect discovery URL at a path issuer.
	// Center Common also recognizes the well-known path prefix convention.
	request := r
	if r.URL.String() != t.discoveryURL {
		target, err := url.Parse(t.discoveryURL)
		if err != nil {
			return nil, err
		}
		request = r.Clone(r.Context())
		request.URL = target
	}
	resp, err := t.next.RoundTrip(request)
	if err == nil && resp.StatusCode == http.StatusNotFound && request != r {
		_ = resp.Body.Close()
		resp, err = t.next.RoundTrip(r)
	}
	if err != nil || resp.StatusCode != http.StatusOK {
		return resp, err
	}
	body, err := copyResponseBody(resp)
	if err != nil {
		return nil, err
	}
	var metadata providerMetadata
	if err := json.Unmarshal(body, &metadata); err != nil {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("decode OIDC metadata: %w", err)
	}
	if err := t.validateMetadata(metadata); err != nil {
		_ = resp.Body.Close()
		return nil, err
	}
	if metadata.ScopesSupported != nil && !slices.Contains(metadata.ScopesSupported, "openid") {
		// Discovery's scope list need not be exhaustive. Always ask for the
		// signed ID token a Shinona login requires.
		metadata.ScopesSupported = append(slices.Clone(metadata.ScopesSupported), "openid")
		body, err := json.Marshal(metadata)
		if err != nil {
			return nil, err
		}
		resp.Body = io.NopCloser(bytes.NewReader(body))
		resp.ContentLength = int64(len(body))
		resp.Header.Del("Content-Length")
	}
	t.metadata.Store(&metadata)
	return resp, nil
}

func (t *providerTransport) validateMetadata(meta providerMetadata) error {
	if meta.Issuer != t.issuer {
		return errors.New("OIDC discovery issuer did not match the configured issuer")
	}
	for _, endpoint := range []string{meta.AuthorizationEndpoint, meta.TokenEndpoint} {
		if err := t.validate(endpoint); err != nil {
			return err
		}
	}
	for _, endpoint := range []string{meta.JWKSURI, meta.UserinfoEndpoint} {
		if endpoint != "" {
			if err := t.validate(endpoint); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *exchangeResult) captureToken(contentType string, body []byte) error {
	e.IDToken, e.AccessToken, e.TokenType = "", "", ""
	mediaType, _, _ := mime.ParseMediaType(contentType)
	switch mediaType {
	case "application/x-www-form-urlencoded", "text/plain":
		values, err := url.ParseQuery(string(body))
		if err != nil {
			return err
		}
		e.IDToken, e.AccessToken, e.TokenType = values.Get("id_token"), values.Get("access_token"), values.Get("token_type")
	default:
		if err := json.Unmarshal(body, e); err != nil {
			return err
		}
	}
	if e.IDToken == "" {
		return errors.New("OAuth response is missing the ID token")
	}
	if e.AccessToken == "" {
		return errors.New("OAuth response is missing the access token")
	}
	return nil
}

func copyResponseBody(resp *http.Response) ([]byte, error) {
	defer func(body io.ReadCloser) { _ = body.Close() }(resp.Body)
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOIDCResponse+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxOIDCResponse {
		return nil, errors.New("OIDC response is too large")
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return body, nil
}

package oidc

import (
	"errors"
	"testing"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
)

func TestProductionDiscoveryRejectsLocalIssuer(t *testing.T) {
	for _, issuer := range []string{"https://127.0.0.1:9", "https://192.168.0.1:9"} {
		_, err := New(t.Context(), issuer, "fixture", "secret", "https://example.com/auth/oauth/callback")
		if !errors.Is(err, httpclient.ErrPrivateEndpoint) {
			t.Errorf("private issuer %q returned %v", issuer, err)
		}
	}
}

func TestCheckHTTPS(t *testing.T) {
	for _, endpoint := range []string{"https://issuer.example", "https://127.0.0.1:9", "https://192.168.0.1:9"} {
		if err := checkHTTPS(endpoint); err != nil {
			t.Errorf("valid HTTPS endpoint %q rejected: %v", endpoint, err)
		}
	}
}

func TestNewAllowingPrivateRejectsInvalidIssuer(t *testing.T) {
	for _, issuer := range []string{
		"http://127.0.0.1:9",
		"https://user:password@127.0.0.1:9",
		"https://127.0.0.1:9#fragment",
		"https:///issuer",
		"https://%",
	} {
		t.Run(issuer, func(t *testing.T) {
			want := checkHTTPS(issuer)
			if want == nil {
				t.Fatal("invalid issuer passed HTTPS validation")
			}
			provider, err := NewAllowingPrivate(t.Context(), issuer, "fixture", "secret", "https://example.com/auth/oauth/callback")
			if provider != nil || err == nil || err.Error() != want.Error() {
				t.Fatalf("invalid issuer returned provider=%v, error=%v; want %v", provider != nil, err, want)
			}
		})
	}
}

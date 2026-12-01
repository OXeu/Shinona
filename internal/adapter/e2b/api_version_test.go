package e2b

import (
	"context"
	"net/http"
	"slices"
	"testing"

	sdk "github.com/eric642/e2b-go-sdk"
)

func TestAPIVersionDiscoverySurvivesProviderReload(t *testing.T) {
	config := Config{APIKey: "fixture", BaseURL: "https://legacy.test", ProjectLeases: &ProjectLeases{}}
	store := openStore(t).E2B
	for _, tc := range []struct {
		name, endpoint, version string
		want                    []bool
	}{
		{name: "first probe", endpoint: "https://legacy.test", want: []bool{false, true}},
		{name: "reload", endpoint: "https://legacy.test/", want: []bool{true}},
		{name: "explicit version", endpoint: "https://legacy.test", version: "v2", want: []bool{false}},
		{name: "different endpoint", endpoint: "https://other.test", want: []bool{false, true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config.BaseURL, config.APIVersion = tc.endpoint, tc.version
			provider, err := New(config, nil, store)
			if err != nil {
				t.Fatal(err)
			}
			var attempts []bool
			_, err = provider.requestSandbox(t.Context(), func(_ context.Context, legacy bool) (*sdk.Sandbox, error) {
				attempts = append(attempts, legacy)
				if !legacy {
					return nil, &sdk.SandboxError{BaseError: sdk.BaseError{StatusCode: http.StatusNotImplemented}}
				}
				return &sdk.Sandbox{}, nil
			})
			if !slices.Equal(attempts, tc.want) {
				t.Fatalf("legacy API attempts = %v, want %v", attempts, tc.want)
			}
			if wantFailure := tc.version == "v2"; (err != nil) != wantFailure {
				t.Fatalf("request returned error %v, want failure = %t", err, wantFailure)
			}
		})
	}
}

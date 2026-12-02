package e2b

import (
	"errors"
	"maps"
	"testing"

	sdk "github.com/eric642/e2b-go-sdk"

	"github.com/OXeu/shinona/internal/sandbox"
)

func TestPreviewTarget(t *testing.T) {
	for _, tc := range []struct {
		name    string
		proxy   string
		scheme  string
		token   string
		wantURL string
		native  string
		headers map[string]string
	}{
		{
			name: "public", scheme: "https", wantURL: "https://3000-box.test.example", native: "https://3000-box.test.example",
		},
		{
			name: "private", scheme: "https", token: "traffic", wantURL: "https://3000-box.test.example",
			headers: map[string]string{"E2b-Traffic-Access-Token": "traffic"},
		},
		{
			name: "direct HTTP", scheme: "http", wantURL: "http://3000-box.test.example",
		},
		{
			name: "custom proxy", scheme: "https", proxy: "https://proxy.example/ingress/", token: "traffic",
			wantURL: "https://proxy.example/ingress/",
			headers: map[string]string{
				"E2b-Sandbox-Id": "box", "E2b-Sandbox-Port": "3000", "E2b-Traffic-Access-Token": "traffic",
			},
		},
		{
			name: "custom proxy without traffic token", scheme: "https", proxy: "https://proxy.example",
			wantURL: "https://proxy.example",
			headers: map[string]string{"E2b-Sandbox-Id": "box", "E2b-Sandbox-Port": "3000"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &Provider{config: Config{ProxyURL: tc.proxy}, dataScheme: tc.scheme, sdkProxyURL: tc.proxy}
			box := &sdk.Sandbox{ID: "box", Domain: "test.example"}
			ws, _, err := p.dataPlane(t.Context(), box, credentials{EnvdToken: "envd-secret", TrafficToken: tc.token})
			if err != nil {
				t.Fatal(err)
			}
			target, err := ws.PreviewTarget(t.Context(), 3000)
			if err != nil {
				t.Fatal(err)
			}
			if target.TargetURL.String() != tc.wantURL || target.NativeURL != tc.native || !maps.Equal(target.Headers, tc.headers) ||
				target.DialContext != nil || target.Close != nil {
				t.Errorf("unexpected target: %+v", target)
			}
			if _, err := ws.PreviewTarget(t.Context(), 3001); err != nil {
				t.Fatal(err)
			}
			if target.TargetURL.String() != tc.wantURL || ws.Workspace.(*workspace).route.target.Host == target.TargetURL.Host && tc.proxy == "" {
				t.Error("building preview URLs mutated a previously issued target or the envd route")
			}
		})
	}
}

func TestPreviewTargetRejectsInvalidPorts(t *testing.T) {
	ws := &projectWorkspace{}
	for _, port := range []int{-1, 0, envdPort, 65536} {
		if _, err := ws.PreviewTarget(t.Context(), port); !errors.Is(err, sandbox.ErrInvalidPort) {
			t.Errorf("port %d returned %v", port, err)
		}
	}
}

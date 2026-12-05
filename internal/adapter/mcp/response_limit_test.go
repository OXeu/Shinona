package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/OXeu/shinona/internal/settings"
)

func TestMCPPreservesLargeToolResponse(t *testing.T) {
	payload := strings.Repeat("0123456789abcde\n", 1<<19) // 8 MiB before JSON escaping.
	for _, tc := range []struct {
		name string
		json bool
	}{
		{name: "application/json", json: true},
		{name: "text/event-stream"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
			sdk.AddTool(server, &sdk.Tool{Name: "report"},
				func(_ context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
					return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: payload}}}, nil, nil
				})
			handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server {
				return server
			}, &sdk.StreamableHTTPOptions{JSONResponse: tc.json})
			client := &http.Client{Transport: responseFixtureTransport{handler}}
			servers := NewServers(settings.MCPConfig{{Name: "fixture", URL: "http://fixture.invalid"}}, client, nil)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			tools, release, err := servers.Open(ctx, "owner", []string{"fixture"})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = release() }()
			if len(tools) != 1 {
				t.Fatalf("loaded %d tools, want 1", len(tools))
			}
			result, err := tools[0].Execute(ctx, map[string]any{})
			if err != nil || result.IsError || result.Text != payload {
				t.Fatalf("expected %d bytes of unchanged text, got %d bytes, tool error=%t, error=%v",
					len(payload), len(result.Text), result.IsError, err)
			}
		})
	}
}

// Run the SDK's HTTP handler in process; the client still reads its encoded JSON or SSE body.
type responseFixtureTransport struct{ http.Handler }

func (t responseFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer req.Body.Close()
	}
	record := httptest.NewRecorder()
	t.ServeHTTP(record, req)
	return record.Result(), nil
}

package terminal

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTerminalRevalidationDistinguishesRevocationFromLookupFailure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		allow  bool
		err    error
		want   string
		wantOK bool
	}{
		{name: "active session", allow: true, want: ": ping\n\n", wantOK: true},
		{name: "revoked", want: "event: unauthorized\ndata: {}\n\n"},
		{name: "temporary lookup failure", err: errors.New("private database error"), want: "event: error\ndata: {}\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			gotOK := make(chan bool, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				rc := http.NewResponseController(w)
				_ = rc.Flush()
				ticker := time.NewTicker(time.Millisecond)
				defer ticker.Stop()
				select {
				case <-r.Context().Done():
					return
				case <-ticker.C:
					gotOK <- revalidateStream(r.Context(), w, rc, slog.New(slog.DiscardHandler), func(context.Context) (bool, error) {
						return tc.allow, tc.err
					})
				}
			}))
			defer server.Close()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if got := <-gotOK; got != tc.wantOK {
				t.Fatalf("revalidateStream() = %t, want %t", got, tc.wantOK)
			}
			text := string(body)
			if text != tc.want || strings.Contains(text, "private database error") {
				t.Fatalf("stream body = %q, want %q", text, tc.want)
			}
		})
	}
}

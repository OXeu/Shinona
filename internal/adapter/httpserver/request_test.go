package httpserver

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAllowedHost(t *testing.T) {
	configured := "app.example:8443"
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	handler := AllowedHost(next, func() string { return configured }, "hooks.example")
	for _, tt := range []struct {
		host string
		want int
	}{
		{"LOCALHOST:8080", http.StatusNoContent},
		{"[::1]:8080", http.StatusNoContent},
		{"127.0.0.1", http.StatusNoContent},
		{"APP.example:8443", http.StatusNoContent},
		{"HOOKS.example", http.StatusNoContent},
		{"app.example", http.StatusForbidden},
		{"hooks.example:8443", http.StatusForbidden},
	} {
		request := httptest.NewRequest(http.MethodGet, "http://"+tt.host, nil)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != tt.want {
			t.Errorf("host %q: status = %d, want %d", tt.host, response.Code, tt.want)
		}
	}

	configured = "new.example"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://new.example", nil))
	if response.Code != http.StatusNoContent {
		t.Errorf("status after changing the configured host = %d", response.Code)
	}
}

func TestSameOriginJSON(t *testing.T) {
	handler := SameOriginJSON(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, tt := range []struct {
		mediaType string
		origin    string
		want      int
	}{
		{"application/json; charset=utf-8", "https://app.example", http.StatusNoContent},
		{"application/json", "https://other.example", http.StatusForbidden},
		{"text/plain", "https://other.example", http.StatusUnsupportedMediaType},
		{"", "", http.StatusUnsupportedMediaType},
	} {
		request := httptest.NewRequest(http.MethodPost, "https://app.example", nil)
		request.Header.Set("Content-Type", tt.mediaType)
		request.Header.Set("Origin", tt.origin)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != tt.want {
			t.Errorf("media type %q, origin %q: status = %d, want %d", tt.mediaType, tt.origin, response.Code, tt.want)
		}
	}
}

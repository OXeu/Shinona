package httpserver

import (
	"mime"
	"net"
	"net/http"
	"slices"
	"strings"
)

// AllowedHost accepts loopback, the current configured host, and explicitly allowed hosts.
func AllowedHost(next http.Handler, configuredHost func() string, additionalHosts ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = strings.Trim(r.Host, "[]")
		}
		loopback := strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
		if !loopback && !strings.EqualFold(r.Host, configuredHost()) &&
			!slices.ContainsFunc(additionalHosts, func(allowed string) bool { return strings.EqualFold(r.Host, allowed) }) {
			http.Error(w, "Request host is unavailable.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// SameOriginJSON requires a JSON content type and applies Go's cross-origin protection.
func SameOriginJSON(next http.Handler) http.Handler {
	protected := http.NewCrossOriginProtection().Handler(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || contentType != "application/json" {
			http.Error(w, "An application/json body is required.", http.StatusUnsupportedMediaType)
			return
		}
		protected.ServeHTTP(w, r)
	})
}

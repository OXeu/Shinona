package preview

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

// Preview requests are sent only to provider-selected endpoints. A process
// proxy from the environment must not intercept private ingress headers.
var directTransport = &http.Transport{
	DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	ForceAttemptHTTP2:     true,
	TLSHandshakeTimeout:   10 * time.Second,
	ResponseHeaderTimeout: 15 * time.Second,
	IdleConnTimeout:       90 * time.Second,
	MaxIdleConns:          100,
}

func (s *Service) proxy(w http.ResponseWriter, r *http.Request, route route, target sandbox.PreviewTarget, upgrade bool) {
	request := r.Clone(r.Context())
	request.URL.RawPath = route.escapedPath
	request.URL.Path, _ = url.PathUnescape(route.escapedPath)
	if upgrade {
		s.proxyWebSocket(w, request, target, route)
		return
	}
	s.proxyHTTP(w, request, target, route)
}

func (s *Service) proxyHTTP(w http.ResponseWriter, r *http.Request, target sandbox.PreviewTarget, route route) {
	transport := directTransport
	if target.DialContext != nil {
		transport = directTransport.Clone()
		transport.DialContext = target.DialContext
		transport.DisableKeepAlives = true
		defer transport.CloseIdleConnections()
	}
	proxy := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(req *httputil.ProxyRequest) {
			req.SetURL(target.TargetURL)
			req.Out.Header.Del("Upgrade")
			req.Out.Header.Del("Connection")
			req.Out.Header.Del("Te")
			req.Out.Trailer = nil
			setUpstreamHeaders(req.Out, req.In, target.Headers, route)
		},
		ModifyResponse: func(response *http.Response) error {
			return protectUpstreamResponse(response, target.TargetURL, route)
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			s.logger().Debug("preview upstream failed", "errorType", errorType(err))
			http.Error(w, "The preview upstream is unavailable.", http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(previewResponseWriter{ResponseWriter: w}, r)
}

// Protect both upstream and error responses. Early hints bypass the
// ReverseProxy response filter, so only forward the final response.
type previewResponseWriter struct {
	http.ResponseWriter
}

func (w previewResponseWriter) WriteHeader(status int) {
	if status >= 200 {
		protectResponse(w.Header())
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w previewResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func setUpstreamHeaders(out, in *http.Request, providerHeaders map[string]string, route route) {
	header := out.Header
	cookies := out.Cookies()
	referer, _ := url.Parse(out.Referer())
	for name := range header {
		switch strings.ToLower(name) {
		case "cookie", "cookie2", "authorization", "proxy-authorization", "referer", "forwarded",
			"e2b-sandbox-id", "e2b-sandbox-port", "e2b-traffic-access-token", "x-access-token":
			delete(header, name)
		default:
			if strings.HasPrefix(strings.ToLower(name), "x-forwarded-") {
				delete(header, name)
			}
		}
	}
	for name, value := range providerHeaders {
		header.Set(name, value)
	}
	for _, cookie := range cookies {
		if !isShinonaCookie(cookie.Name) {
			out.AddCookie(cookie)
		}
	}

	scheme := route.scheme
	if scheme == "" {
		scheme = "http"
		if in.TLS != nil {
			scheme = "https"
		}
	}
	header.Set("X-Forwarded-Proto", scheme)
	header.Set("X-Forwarded-Host", in.Host)
	header.Set("X-Forwarded-Prefix", route.mount)
	if validHTTPURL(referer) && referer.Scheme == scheme && strings.EqualFold(referer.Host, in.Host) &&
		strings.HasPrefix(referer.EscapedPath(), route.mount) {
		header.Set("Referer", referer.String())
	}
}

func isShinonaCookie(name string) bool {
	switch strings.ToLower(name) {
	case "shinona_session", "shinona_oauth_flow", "shinona_oauth":
		return true
	default:
		return false
	}
}

func scopeResponseCookies(header http.Header, mount string) {
	values := header.Values("Set-Cookie")
	header.Del("Set-Cookie")
	for _, value := range values {
		cookie, err := http.ParseSetCookie(value)
		if err != nil || isShinonaCookie(cookie.Name) {
			continue
		}
		pair, attributes, _ := strings.Cut(value, ";")
		parts := []string{strings.TrimSpace(pair)}
		for attribute := range strings.SplitSeq(attributes, ";") {
			attribute = strings.TrimSpace(attribute)
			name, _, _ := strings.Cut(attribute, "=")
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "", "domain", "path":
			default:
				parts = append(parts, attribute)
			}
		}
		parts = append(parts, "Path="+mount)
		header.Add("Set-Cookie", strings.Join(parts, "; "))
	}
}

func protectUpstreamResponse(response *http.Response, endpoint *url.URL, route route) error {
	if response.StatusCode == http.StatusSwitchingProtocols {
		return fmt.Errorf("unexpected preview upstream upgrade")
	}
	for _, name := range []string{
		"Set-Cookie2", "Clear-Site-Data", "WWW-Authenticate", "Alt-Svc", "Strict-Transport-Security",
		"Access-Control-Allow-Credentials",
		"Service-Worker-Allowed", "Refresh", "NEL", "Report-To", "Reporting-Endpoints", "X-Accel-Redirect",
	} {
		response.Header.Del(name)
	}
	scopeResponseCookies(response.Header, route.mount)
	// Response trailers can be populated after the body is read.
	response.Body = withoutTrailers{ReadCloser: response.Body, response: response}
	response.Trailer = nil
	if location := response.Header.Get("Location"); location != "" {
		rewriteLocation(response, endpoint, route, location)
	}
	return nil
}

type withoutTrailers struct {
	io.ReadCloser
	response *http.Response
}

func (b withoutTrailers) Close() error {
	err := b.ReadCloser.Close()
	b.response.Trailer = nil
	return err
}

func rewriteLocation(response *http.Response, endpoint *url.URL, route route, location string) {
	response.Header.Del("Location")
	redirect, err := url.Parse(location)
	if err != nil || response.Request == nil {
		return
	}
	resolved := response.Request.URL.ResolveReference(redirect)
	if !validHTTPURL(resolved) {
		return
	}
	path, mounted := strings.CutPrefix(resolved.EscapedPath(), route.mount)
	forwarded := response.Request.Header
	matchesMount := mounted && strings.EqualFold(resolved.Host, forwarded.Get("X-Forwarded-Host")) &&
		resolved.Scheme == forwarded.Get("X-Forwarded-Proto")
	matchesEndpoint := strings.EqualFold(resolved.Host, endpoint.Host)
	if !matchesEndpoint && !matchesMount && !isForwardedLoopback(resolved, route.session.port) {
		return
	}
	if !mounted {
		if matchesEndpoint {
			base := strings.TrimRight(endpoint.EscapedPath(), "/")
			if path == base || strings.HasPrefix(path, base+"/") {
				path = strings.TrimPrefix(path, base)
			}
		}
		path = strings.TrimPrefix(path, "/")
	}
	if !validPath(path) {
		return
	}
	value := url.URL{RawPath: route.mount + path, RawQuery: resolved.RawQuery, ForceQuery: resolved.ForceQuery,
		Fragment: resolved.Fragment, RawFragment: resolved.RawFragment}
	value.Path, _ = url.PathUnescape(value.RawPath)
	response.Header.Set("Location", value.String())
}

func isForwardedLoopback(endpoint *url.URL, port int) bool {
	if endpoint.Port() != strconv.Itoa(port) {
		return false
	}
	host := endpoint.Hostname()
	addr, _ := netip.ParseAddr(host)
	return strings.EqualFold(host, "localhost") || addr.Unmap().IsLoopback()
}

func errorType(err error) string { return fmt.Sprintf("%T", err) }

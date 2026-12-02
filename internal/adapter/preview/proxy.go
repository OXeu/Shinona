package preview

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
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
		s.proxyWebSocket(w, request, target, route.sandboxed)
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
			setUpstreamHeaders(req.Out.Header, target.Headers)
		},
		ModifyResponse: func(response *http.Response) error {
			return protectUpstreamResponse(response, target.TargetURL, route)
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			s.logger().Debug("preview upstream failed", "errorType", errorType(err))
			http.Error(w, "The preview upstream is unavailable.", http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(previewResponseWriter{ResponseWriter: w, sandboxed: route.sandboxed}, r)
}

// Protect both upstream and error responses. Early hints bypass the
// ReverseProxy response filter, so only forward the final response.
type previewResponseWriter struct {
	http.ResponseWriter
	sandboxed bool
}

func (w previewResponseWriter) WriteHeader(status int) {
	if status >= 200 {
		protectResponse(w.Header(), w.sandboxed)
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w previewResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func setUpstreamHeaders(header http.Header, providerHeaders map[string]string) {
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
}

func protectUpstreamResponse(response *http.Response, endpoint *url.URL, route route) error {
	if response.StatusCode == http.StatusSwitchingProtocols {
		return fmt.Errorf("unexpected preview upstream upgrade")
	}
	for _, name := range []string{
		"Set-Cookie", "Set-Cookie2", "Clear-Site-Data", "WWW-Authenticate", "Alt-Svc", "Strict-Transport-Security",
		"Access-Control-Allow-Credentials",
		"Service-Worker-Allowed", "Refresh", "NEL", "Report-To", "Reporting-Endpoints", "X-Accel-Redirect",
	} {
		response.Header.Del(name)
	}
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
	if !validHTTPURL(resolved) || !strings.EqualFold(resolved.Host, endpoint.Host) || resolved.Scheme != endpoint.Scheme {
		return
	}
	base := strings.TrimRight(endpoint.EscapedPath(), "/")
	path, withinBase := strings.CutPrefix(resolved.EscapedPath(), base+"/")
	if !withinBase || !validPath(path) {
		return
	}
	value := url.URL{RawPath: route.mount + path, RawQuery: resolved.RawQuery, ForceQuery: resolved.ForceQuery,
		Fragment: resolved.Fragment, RawFragment: resolved.RawFragment}
	value.Path, _ = url.PathUnescape(value.RawPath)
	response.Header.Set("Location", value.String())
}

func errorType(err error) string { return fmt.Sprintf("%T", err) }

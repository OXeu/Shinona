package preview

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

type ownerSession struct {
	owner, id string
	port      int
}

type route struct {
	session     ownerSession
	mount       string
	escapedPath string
	scheme      string
}

func sessionPath(session ownerSession) string {
	return sessionPrefix + url.PathEscape(session.id) + "/ports/" + strconv.Itoa(session.port) + "/"
}

func (s *Service) ProxyHandler(requireUser func(http.Handler) http.Handler) http.Handler {
	var handler http.Handler = http.HandlerFunc(s.sessionProxy)
	if requireUser != nil {
		handler = requireUser(handler)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		protectResponse(w.Header())
		handler.ServeHTTP(w, r)
	})
}

func (s *Service) sessionProxy(w http.ResponseWriter, r *http.Request) {
	owner := auth.CurrentUser(r.Context()).ID
	if owner == "" {
		http.Error(w, "Sign in required.", http.StatusUnauthorized)
		return
	}
	rest, prefix := strings.CutPrefix(r.URL.EscapedPath(), sessionPrefix)
	id, rest, session := strings.Cut(rest, "/")
	rest, ports := strings.CutPrefix(rest, "ports/")
	rawPort, suffix, trailing := strings.Cut(rest, "/")
	if !prefix || !session || !ports || id == "" {
		http.NotFound(w, r)
		return
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil || !sandbox.ValidPreviewPort(port) || rawPort != strconv.Itoa(port) {
		http.Error(w, sandbox.ErrInvalidPort.Error(), http.StatusBadRequest)
		return
	}
	sessionID, err := url.PathUnescape(id)
	// The escaped ID is also part of the cookie Path attribute.
	if err != nil || !validSegment(sessionID) || strings.Contains(id, ";") || !validPath(suffix) {
		http.NotFound(w, r)
		return
	}
	mount := sessionPrefix + id + "/ports/" + rawPort + "/"
	if !trailing {
		redirectToMount(w, r, mount)
		return
	}
	s.servePreview(w, r, route{
		session: ownerSession{owner, sessionID, port}, mount: mount,
		escapedPath: "/" + suffix, scheme: s.AppScheme,
	})
}

func (s *Service) IsolatedOriginHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		protectResponse(w.Header())
		origin, err := ParseOrigin(s.PreviewOrigin)
		rest, prefix := strings.CutPrefix(r.URL.EscapedPath(), isolatedPrefix)
		token, suffix, trailing := strings.Cut(rest, "/")
		if err != nil || !strings.EqualFold(origin.Host, r.Host) || !prefix || token == "" || !validPath(suffix) {
			http.NotFound(w, r)
			return
		}
		claims, err := s.verifyToken(token, origin.String())
		if err != nil {
			http.Error(w, errInvalidToken.Error(), http.StatusUnauthorized)
			return
		}
		mount := isolatedPrefix + token + "/"
		if !trailing {
			redirectToMount(w, r, mount)
			return
		}
		s.servePreview(w, r, route{
			session: ownerSession{claims.Owner, claims.SessionID, claims.Port}, mount: mount,
			escapedPath: "/" + suffix, scheme: origin.Scheme,
		})
	})
}

func redirectToMount(w http.ResponseWriter, r *http.Request, mount string) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		mount += "?" + r.URL.RawQuery
	}
	w.Header().Set("Location", mount)
	w.WriteHeader(http.StatusTemporaryRedirect)
}

func validPath(escaped string) bool {
	decoded, err := url.PathUnescape(escaped)
	if err != nil {
		return false
	}
	for segment := range strings.SplitSeq(decoded, "/") {
		if !validSegment(segment) {
			return false
		}
	}
	return true
}

func validSegment(segment string) bool {
	return segment != "." && segment != ".." && strings.IndexFunc(segment, func(r rune) bool {
		return r < ' ' || r == 127 || r == '/' || r == '\\'
	}) < 0
}

func (s *Service) servePreview(w http.ResponseWriter, r *http.Request, route route) {
	if strings.EqualFold(r.Header.Get("Service-Worker"), "script") || r.Header.Get("Sec-Fetch-Dest") == "serviceworker" {
		http.Error(w, "Service workers are unavailable in previews.", http.StatusForbidden)
		return
	}
	upgrade := strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
	if upgrade && !s.allowUpgrade(w, r) {
		return
	}

	// A target backed by an SSH dialer can borrow the workspace's transport.
	// Keep its inspection lease through the response, including upgrades.
	var detached sandbox.PreviewTarget
	served := false
	session := route.session
	err := s.inspectTarget(r.Context(), session.owner, session.id, session.port,
		func(ctx context.Context, target sandbox.PreviewTarget) {
			if target.DialContext == nil && target.Close == nil {
				detached = target
				return
			}
			if !served {
				served = true
				s.proxy(w, r.WithContext(ctx), route, target, upgrade)
			}
		})
	switch {
	case served:
		return
	case err != nil:
		s.writeTargetError(w, err)
	case detached.TargetURL != nil:
		s.proxy(w, r, route, detached, upgrade)
	default:
		s.writeTargetError(w, sandbox.ErrPreviewUnsupported)
	}
}

func (s *Service) writeTargetError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sandbox.ErrInvalidPort):
		http.Error(w, sandbox.ErrInvalidPort.Error(), http.StatusBadRequest)
	case errors.Is(err, run.ErrSession), errors.Is(err, run.ErrWorkspaceUnavailable),
		errors.Is(err, sandbox.ErrWorkspaceMissing), errors.Is(err, sandbox.ErrPreviewUnsupported):
		http.Error(w, sandbox.ErrPreviewUnsupported.Error(), http.StatusNotFound)
	case errors.Is(err, run.ErrWorkspaceBusy):
		http.Error(w, "The preview workspace is busy.", http.StatusServiceUnavailable)
	default:
		s.logger().Debug("preview target unavailable", "errorType", errorType(err))
		http.Error(w, sandbox.ErrPreviewUnsupported.Error(), http.StatusBadGateway)
	}
}

func protectResponse(header http.Header) {
	header.Set("Cache-Control", "no-store")
	header.Set("Referrer-Policy", "same-origin")
	header.Set("X-Content-Type-Options", "nosniff")
}

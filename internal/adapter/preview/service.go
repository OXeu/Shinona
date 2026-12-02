// Package preview discovers sandbox ports and proxies authorized previews.
package preview

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

const (
	sessionPrefix  = "/api/preview/v1/sessions/"
	isolatedPrefix = "/preview/"
	tokenTTL       = 15 * time.Minute
)

type WorkspaceInspector interface {
	InspectWorkspace(ctx context.Context, owner, sessionID string, fn func(context.Context, sandbox.Workspace) error) error
}

// Service configuration is set before serving requests. Its zero value has
// preview disabled until an Inspector is provided.
type Service struct {
	Inspector      WorkspaceInspector
	AppScheme      string
	PreviewOrigin  string
	SigningSecret  []byte
	AllowWebSocket bool
	Now            func() time.Time
	Logger         *slog.Logger

	secretOnce sync.Once
	secret     [32]byte
}

type PreviewAccess struct {
	Mode      string    `json:"mode"`
	URL       string    `json:"url"`
	Port      int       `json:"port"`
	ExpiresAt time.Time `json:"expiresAt,omitzero"`
}

func (s *Service) ListPorts(ctx context.Context, owner, sessionID string) ([]sandbox.ListeningPort, error) {
	if s.Inspector == nil {
		return nil, sandbox.ErrPreviewUnsupported
	}
	var ports []sandbox.ListeningPort
	err := s.Inspector.InspectWorkspace(ctx, owner, sessionID, func(ctx context.Context, ws sandbox.Workspace) error {
		var err error
		ports, err = sandbox.DetectListeningPorts(ctx, ws)
		return err
	})
	if err != nil {
		return nil, err
	}
	return ports, nil
}

func (s *Service) IssueAccess(ctx context.Context, owner, sessionID string, port int) (PreviewAccess, error) {
	var nativeURL string
	err := s.inspectTarget(ctx, owner, sessionID, port, func(_ context.Context, target sandbox.PreviewTarget) {
		nativeURL = target.NativeURL
	})
	if err != nil {
		return PreviewAccess{}, err
	}
	if s.PreviewOrigin != "" {
		return s.issueTokenAccess(owner, sessionID, port)
	}
	if nativeURL != "" {
		return PreviewAccess{Mode: "e2b_native", URL: nativeURL, Port: port}, nil
	}
	return PreviewAccess{Mode: "direct_proxy", URL: sessionPath(ownerSession{owner, sessionID, port}), Port: port}, nil
}

func (s *Service) inspectTarget(
	ctx context.Context, owner, sessionID string, port int, use func(context.Context, sandbox.PreviewTarget),
) error {
	if !sandbox.ValidPreviewPort(port) {
		return sandbox.ErrInvalidPort
	}
	if s.Inspector == nil {
		return sandbox.ErrPreviewUnsupported
	}
	return s.Inspector.InspectWorkspace(ctx, owner, sessionID, func(ctx context.Context, ws sandbox.Workspace) error {
		provider, ok := ws.(sandbox.PortPreviewWorkspace)
		if !ok {
			return sandbox.ErrPreviewUnsupported
		}
		target, err := provider.PreviewTarget(ctx, port)
		if target.Close != nil {
			defer func() {
				if err := target.Close(); err != nil {
					s.logger().Warn("preview target cleanup failed")
				}
			}()
		}
		if err != nil {
			return err
		}
		if !validHTTPURL(target.TargetURL) {
			return sandbox.ErrPreviewUnsupported
		}
		use(ctx, target)
		return nil
	})
}

func validHTTPURL(endpoint *url.URL) bool {
	return endpoint != nil && endpoint.Hostname() != "" && endpoint.User == nil && endpoint.Opaque == "" &&
		(endpoint.Scheme == "http" || endpoint.Scheme == "https")
}

// ParseOrigin validates and normalizes an HTTP or HTTPS preview origin.
func ParseOrigin(value string) (*url.URL, error) {
	origin, err := url.Parse(strings.TrimSuffix(value, "/"))
	if err != nil || !validHTTPURL(origin) || origin.Path != "" || strings.ContainsAny(value, "?#") ||
		strings.HasSuffix(origin.Host, ":") {
		return nil, errors.New("invalid preview origin")
	}
	if port := origin.Port(); port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return nil, errors.New("invalid preview origin")
		}
		origin.Host = strings.TrimSuffix(origin.Host, ":"+port)
		if origin.Scheme == "http" && number != 80 || origin.Scheme == "https" && number != 443 {
			origin.Host += ":" + strconv.FormatUint(number, 10)
		}
	}
	return origin, nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) logger() *slog.Logger {
	return cmp.Or(s.Logger, slog.Default())
}

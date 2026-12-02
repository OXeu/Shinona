package e2b

import (
	"context"
	"net/netip"
	"net/url"
	"strconv"

	"github.com/OXeu/shinona/internal/sandbox"
)

var _ sandbox.PortPreviewWorkspace = (*projectWorkspace)(nil)

func (w *projectWorkspace) PreviewTarget(ctx context.Context, port int) (sandbox.PreviewTarget, error) {
	if !sandbox.ValidPreviewPort(port) {
		return sandbox.PreviewTarget{}, sandbox.ErrInvalidPort
	}
	if err := ctx.Err(); err != nil {
		return sandbox.PreviewTarget{}, err
	}
	ws, ok := w.Workspace.(*workspace)
	if !ok || w.box == nil || ws.route.target == nil {
		return sandbox.PreviewTarget{}, sandbox.ErrPreviewUnsupported
	}

	// dataPlane uses the envd host for a direct route and otherwise keeps
	// the configured ingress base URL. Recover that distinction from the route.
	route := ws.route
	endpoint := route.target.Clone()
	headers := make(map[string]string)
	direct := endpoint.Host == w.box.GetHost(envdPort) && endpoint.Path == ""
	if direct {
		endpoint.Host = w.box.GetHost(port)
	} else {
		headers["E2b-Sandbox-Id"] = route.id
		headers["E2b-Sandbox-Port"] = strconv.Itoa(port)
	}
	if route.trafficToken != "" {
		headers["E2b-Traffic-Access-Token"] = route.trafficToken
	}
	target := sandbox.PreviewTarget{TargetURL: endpoint, Headers: headers}
	if direct && route.trafficToken == "" && nativePreviewHost(endpoint) {
		target.NativeURL = endpoint.String()
	}
	return target, nil
}

func nativePreviewHost(endpoint *url.URL) bool {
	// In SDK debug mode GetHost returns localhost:<port>.
	host := endpoint.Hostname()
	_, err := netip.ParseAddr(host)
	return endpoint.Scheme == "https" && endpoint.Port() == "" && host != "localhost" && err != nil
}

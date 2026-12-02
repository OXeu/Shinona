package preview

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/OXeu/shinona/internal/sandbox"
)

func (s *Service) allowUpgrade(w http.ResponseWriter, r *http.Request, route route) bool {
	switch {
	case !s.AllowWebSocket:
		http.Error(w, "HTTP-only preview mode. WebSockets are unavailable.", http.StatusNotImplemented)
	case !websocket.IsWebSocketUpgrade(r) || r.Method != http.MethodGet:
		http.Error(w, "Invalid WebSocket upgrade.", http.StatusBadRequest)
	case !webSocketOriginAllowed(r, route.sandboxed):
		http.Error(w, "WebSocket origin is forbidden.", http.StatusForbidden)
	default:
		if _, ok := w.(http.Hijacker); ok {
			return true
		}
		http.Error(w, "HTTP-only preview mode. WebSocket upgrades are unavailable.", http.StatusNotImplemented)
	}
	return false
}

func webSocketOriginAllowed(r *http.Request, sandboxed bool) bool {
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return true
	}
	if len(origins) != 1 {
		return false
	}
	if sandboxed && origins[0] == "null" {
		return true
	}
	origin, err := url.Parse(origins[0])
	return err == nil && validHTTPURL(origin) && strings.EqualFold(origin.Host, r.Host) &&
		origin.Path == "" && origin.RawQuery == "" && origin.Fragment == ""
}

func (s *Service) proxyWebSocket(w http.ResponseWriter, r *http.Request, target sandbox.PreviewTarget, sandboxed bool) {
	upstream, err := dialWebSocket(r, target)
	if err != nil {
		s.logger().Debug("preview WebSocket upstream failed", "errorType", errorType(err))
		http.Error(w, "The preview upstream could not upgrade to WebSockets.", http.StatusBadGateway)
		return
	}
	defer func() { _ = upstream.Close() }()

	headers := make(http.Header)
	protectResponse(headers, sandboxed)
	if protocol := upstream.Subprotocol(); protocol != "" {
		headers.Set("Sec-WebSocket-Protocol", protocol)
	}
	upgrader := websocket.Upgrader{
		HandshakeTimeout: 10 * time.Second,
		CheckOrigin:      func(r *http.Request) bool { return webSocketOriginAllowed(r, sandboxed) },
	}
	client, err := upgrader.Upgrade(w, r, headers)
	if err != nil {
		return
	}
	defer func() { _ = client.Close() }()
	bridgeWebSockets(r.Context(), client, upstream)
}

func dialWebSocket(r *http.Request, target sandbox.PreviewTarget) (*websocket.Conn, error) {
	out := r.Clone(r.Context())
	(&httputil.ProxyRequest{In: r, Out: out}).SetURL(target.TargetURL)
	setUpstreamHeaders(out.Header, target.Headers)
	for _, name := range []string{"Connection", "Upgrade", "Sec-WebSocket-Key", "Sec-WebSocket-Version",
		"Sec-WebSocket-Protocol", "Sec-WebSocket-Extensions", "Transfer-Encoding", "Content-Length"} {
		out.Header.Del(name)
	}
	if out.Header.Get("Origin") != "" {
		origin := url.URL{Scheme: out.URL.Scheme, Host: out.URL.Host}
		out.Header.Set("Origin", origin.String())
	}
	if out.URL.Scheme == "https" {
		out.URL.Scheme = "wss"
	} else {
		out.URL.Scheme = "ws"
	}

	// SSH channels do not implement net.Conn deadlines. Closing the wire
	// connection on cancellation also bounds a stalled HTTP upgrade there.
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer cancel()
	stop := context.AfterFunc(r.Context(), cancel)
	defer stop()
	timer := time.AfterFunc(10*time.Second, cancel)
	defer timer.Stop()
	dial := target.DialContext
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	if r.Context().Err() != nil {
		return nil, r.Context().Err()
	}

	var stopWire func() bool
	dialer := websocket.Dialer{
		Subprotocols: websocket.Subprotocols(r),
		NetDialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			conn, err := dial(ctx, network, address)
			if err == nil {
				stopWire = context.AfterFunc(ctx, func() { _ = conn.Close() })
			}
			return conn, err
		},
	}
	conn, response, err := dialer.DialContext(ctx, out.URL.String(), out.Header)
	if stopWire != nil {
		stopWire()
	}
	if err != nil && response != nil {
		_ = response.Body.Close()
	}
	return conn, err
}

func bridgeWebSockets(ctx context.Context, client, upstream *websocket.Conn) {
	finished := make(chan struct{}, 2)
	go relayWebSocket(upstream, client, finished)
	go relayWebSocket(client, upstream, finished)
	remaining := 2
	select {
	case <-finished:
		remaining--
	case <-ctx.Done():
	}
	_ = client.Close()
	_ = upstream.Close()
	for range remaining {
		<-finished
	}
}

func relayWebSocket(dst, src *websocket.Conn, finished chan<- struct{}) {
	defer func() { finished <- struct{}{} }()
	for {
		kind, reader, err := src.NextReader()
		if err != nil {
			forwardWebSocketClose(dst, err)
			return
		}
		_ = dst.SetWriteDeadline(time.Now().Add(10 * time.Second))
		writer, err := dst.NextWriter(kind)
		if err != nil {
			return
		}
		_, err = io.Copy(writer, reader)
		if closeErr := writer.Close(); err != nil || closeErr != nil {
			return
		}
	}
}

func forwardWebSocketClose(dst *websocket.Conn, err error) {
	code, text := websocket.CloseGoingAway, ""
	if closeErr, ok := errors.AsType[*websocket.CloseError](err); ok {
		switch closeErr.Code {
		case websocket.CloseNoStatusReceived, websocket.CloseAbnormalClosure, websocket.CloseTLSHandshake:
		default:
			code, text = closeErr.Code, closeErr.Text
		}
	}
	_ = dst.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, text), time.Now().Add(time.Second))
}

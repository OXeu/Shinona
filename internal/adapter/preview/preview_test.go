package preview

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

const testOwner, testSession, testPort = "owner", "session", 3000

var _ WorkspaceInspector = (*run.Service)(nil)

type previewInspector func(context.Context, string, string, func(context.Context, sandbox.Workspace) error) error

func (f previewInspector) InspectWorkspace(
	ctx context.Context, owner, id string, inspect func(context.Context, sandbox.Workspace) error,
) error {
	return f(ctx, owner, id, inspect)
}

type previewWorkspace struct {
	sandbox.Workspace
	target sandbox.PreviewTarget
}

func (w previewWorkspace) PreviewTarget(_ context.Context, port int) (sandbox.PreviewTarget, error) {
	if port != testPort {
		return sandbox.PreviewTarget{}, sandbox.ErrInvalidPort
	}
	return w.target, nil
}

func (previewWorkspace) Exec(context.Context, sandbox.Command) (sandbox.Result, error) {
	return sandbox.Result{Stdout: "1\ntcp 00000000:0BB8 100\nproc 100 node\n"}, nil
}

func testService(t *testing.T, upstream string) *Service {
	t.Helper()
	endpoint, err := url.Parse(upstream)
	if err != nil {
		t.Fatal(err)
	}
	return &Service{Inspector: workspaceInspector(previewWorkspace{target: sandbox.PreviewTarget{TargetURL: endpoint}})}
}

func workspaceInspector(ws sandbox.Workspace) previewInspector {
	return func(ctx context.Context, owner, id string, inspect func(context.Context, sandbox.Workspace) error) error {
		if owner != testOwner || id != testSession {
			return run.ErrSession
		}
		return inspect(ctx, ws)
	}
}

func testRequireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie("shinona")
		if err != nil {
			http.Error(w, "Sign in required.", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: cookie.Value})))
	})
}

func testRequest(t *testing.T, method, path string, body io.Reader) *http.Request {
	t.Helper()
	return httptest.NewRequestWithContext(t.Context(), method, path, body)
}

func TestSandboxedHTTPProxy(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/ingress/assets/a%20b" || r.URL.RawQuery != "part=2" {
			t.Errorf("upstream request URL = %s", r.URL)
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Referer") != "" ||
			r.Header.Get("X-Forwarded-Host") != "" || r.Header.Get("E2b-Sandbox-Id") != "" {
			t.Error("upstream received client credentials or routing headers")
		}
		if r.Header.Get("X-Test") != "forwarded" || r.Header.Get("E2b-Traffic-Access-Token") != "provider" {
			t.Error("upstream did not receive request and provider headers")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || (r.Method == http.MethodPost && string(body) != "payload") ||
			(r.Method == http.MethodGet && len(body) != 0) {
			t.Errorf("upstream %s body = %q, %v", r.Method, body, err)
		}
		w.Header().Set("Set-Cookie", "early=secret")
		w.WriteHeader(http.StatusEarlyHints)
		w.Header().Set("Set-Cookie", "upstream=secret")
		w.Header().Set("Clear-Site-Data", `"*"`)
		w.Header().Set("Content-Security-Policy", "sandbox allow-same-origin")
		w.Header().Set("Cache-Control", "public")
		w.Header().Set("X-Preview-Test", r.Method)
		w.Header().Set("Trailer", "Set-Cookie")
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, "answer")
		w.Header().Set("Set-Cookie", "trailer=secret")
	}))
	defer upstream.Close()

	endpoint, err := url.Parse(upstream.URL + "/ingress/")
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{Inspector: workspaceInspector(previewWorkspace{target: sandbox.PreviewTarget{
		TargetURL: endpoint, Headers: map[string]string{"E2b-Traffic-Access-Token": "provider"},
	}})}
	access, err := service.IssueAccess(t.Context(), testOwner, testSession, testPort)
	if err != nil || access.Mode != "sandboxed_proxy" || access.URL != "/api/preview/v1/sessions/session/ports/3000/" ||
		access.Port != testPort || !access.ExpiresAt.IsZero() {
		t.Fatalf("issue access = %+v, %v", access, err)
	}
	handler := service.ProxyHandler(testRequireUser)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			var body io.Reader
			if method == http.MethodPost {
				body = strings.NewReader("payload")
			}
			req := testRequest(t, method, access.URL+"assets/a%20b?part=2", body)
			req.AddCookie(&http.Cookie{Name: "shinona", Value: testOwner})
			req.Header.Set("Authorization", "Bearer client")
			req.Header.Set("Referer", "https://app.example/private")
			req.Header.Set("X-Forwarded-Host", "fake.example")
			req.Header.Set("E2b-Sandbox-Id", "spoofed")
			req.Header.Set("E2b-Traffic-Access-Token", "spoofed")
			req.Header.Set("X-Test", "forwarded")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, req)
			if response.Code != http.StatusAccepted || response.Body.String() != "answer" ||
				response.Header().Get("X-Preview-Test") != method {
				t.Fatalf("proxy response = %d, %q, %v", response.Code, response.Body, response.Header())
			}
			assertProtectedResponse(t, response.Header())
			if values := response.Header().Values("Content-Security-Policy"); len(values) != 1 ||
				values[0] != "sandbox allow-scripts allow-forms allow-downloads allow-popups" {
				t.Errorf("proxy CSP = %q", response.Header().Get("Content-Security-Policy"))
			}
		})
	}

	for _, tc := range []struct {
		owner, suffix string
		want          int
	}{
		{want: http.StatusUnauthorized},
		{owner: "other", want: http.StatusNotFound},
		{owner: testOwner, suffix: "%2e%2e/private", want: http.StatusNotFound},
	} {
		req := testRequest(t, http.MethodGet, access.URL+tc.suffix, nil)
		if tc.owner != "" {
			req.AddCookie(&http.Cookie{Name: "shinona", Value: tc.owner})
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != tc.want {
			t.Errorf("proxy response = %d, want %d", response.Code, tc.want)
		}
	}
}

func assertProtectedResponse(t *testing.T, header http.Header) {
	t.Helper()
	for name, want := range map[string]string{
		"Set-Cookie": "", "Clear-Site-Data": "", "Trailer:Set-Cookie": "", "Cache-Control": "no-store",
		"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer",
	} {
		if got := header.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestListPortsAndNativeAccess(t *testing.T) {
	service := &Service{Inspector: workspaceInspector(previewWorkspace{target: sandbox.PreviewTarget{
		TargetURL: &url.URL{Scheme: "https", Host: "provider.example"},
		NativeURL: "https://native.example",
	}})}
	ports, err := service.ListPorts(t.Context(), testOwner, testSession)
	wantPort := sandbox.ListeningPort{Port: testPort, Address: "0.0.0.0", Protocol: "tcp", Process: "node"}
	if err != nil || len(ports) != 1 || ports[0] != wantPort {
		t.Errorf("ListPorts = %+v, %v", ports, err)
	}
	access, err := service.IssueAccess(t.Context(), testOwner, testSession, testPort)
	if err != nil || access != (PreviewAccess{Mode: "e2b_native", URL: "https://native.example", Port: testPort}) {
		t.Errorf("native access = %+v, %v", access, err)
	}
	if _, err := service.IssueAccess(t.Context(), "other", testSession, testPort); !errors.Is(err, run.ErrSession) {
		t.Errorf("access for another owner returned %v", err)
	}
	if _, err := service.IssueAccess(t.Context(), testOwner, testSession, sandbox.EnvdPort); !errors.Is(err, sandbox.ErrInvalidPort) {
		t.Errorf("access to reserved envd port returned %v", err)
	}
	service.Inspector = workspaceInspector(struct{ sandbox.Workspace }{})
	if _, err := service.IssueAccess(t.Context(), testOwner, testSession, testPort); !errors.Is(err, sandbox.ErrPreviewUnsupported) {
		t.Errorf("access to unsupported workspace returned %v", err)
	}
}

func TestIsolatedOriginToken(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("isolated request leaked credentials")
		}
		w.Header().Set("Set-Cookie", "isolated=secret")
		if r.URL.Path == "/go" {
			http.Redirect(w, r, "/assets/a%20b?x=1#detail", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "isolated")
	}))
	defer upstream.Close()
	now := time.Date(2026, 12, 2, 1, 0, 0, 123, time.UTC)
	service := testService(t, upstream.URL)
	service.Now = func() time.Time { return now }
	service.PreviewOrigin = "https://preview.example/"
	access, err := service.IssueAccess(t.Context(), testOwner, testSession, testPort)
	if err != nil || access.Mode != "isolated_origin" || access.Port != testPort ||
		!access.ExpiresAt.Equal(now.Add(15*time.Minute)) || !strings.HasPrefix(access.URL, "https://preview.example/preview/") {
		t.Fatalf("isolated access = %+v, %v", access, err)
	}
	handler := service.IsolatedOriginHandler()
	req := testRequest(t, http.MethodGet, access.URL, nil)
	req.AddCookie(&http.Cookie{Name: "shinona", Value: "should-not-forward"})
	req.Header.Set("Authorization", "Bearer client")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusOK || response.Body.String() != "isolated" || response.Header().Get("Content-Security-Policy") != "" {
		t.Fatalf("isolated response = %d, %q, %v", response.Code, response.Body, response.Header())
	}
	assertProtectedResponse(t, response.Header())

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, testRequest(t, http.MethodGet, access.URL+"go", nil))
	wantLocation := strings.TrimPrefix(access.URL, "https://preview.example") + "assets/a%20b?x=1#detail"
	if response.Code != http.StatusFound || response.Header().Get("Location") != wantLocation {
		t.Errorf("isolated redirect = %d %q, want %q", response.Code, response.Header().Get("Location"), wantLocation)
	}

	tampered := strings.Replace(access.URL, isolatedPrefix, isolatedPrefix+"x", 1)
	wrongHost := strings.Replace(access.URL, "preview.example", "app.example", 1)
	for _, tc := range []struct {
		name, path string
		want       int
	}{
		{name: "tampered", path: tampered, want: http.StatusUnauthorized},
		{name: "wrong host", path: wrongHost, want: http.StatusNotFound},
		{name: "expired", path: access.URL, want: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "expired" {
				now = access.ExpiresAt
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, testRequest(t, http.MethodGet, tc.path, nil))
			if response.Code != tc.want {
				t.Errorf("isolated response = %d, want %d", response.Code, tc.want)
			}
		})
	}
}

func TestWebSocketPreview(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/hmr" || r.URL.Query().Get("token") != "vite" || r.Header.Get("Cookie") != "" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("X-Preview-Test") != "forwarded" {
			t.Errorf("unexpected upstream WebSocket request %s", r.URL)
		}
		upgrader := websocket.Upgrader{Subprotocols: []string{"vite-hmr"}}
		ws, err := upgrader.Upgrade(w, r, http.Header{"Set-Cookie": {"websocket=secret"}})
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = ws.Close() }()
		for {
			msgType, msg, err := ws.ReadMessage()
			if err != nil {
				return
			}
			if err := ws.WriteMessage(msgType, msg); err != nil {
				return
			}
		}
	}))
	defer upstream.Close()

	t.Run("echo through a leased dialer", func(t *testing.T) {
		testLeasedWebSocket(t, upstream.URL)
	})
	t.Run("disabled", func(t *testing.T) {
		testUnavailableWebSocket(t, upstream.URL, false)
	})
	t.Run("unavailable", func(t *testing.T) {
		testUnavailableWebSocket(t, upstream.URL, true)
	})
}

type deadlineUnsupportedConn struct{ net.Conn }

func (deadlineUnsupportedConn) SetDeadline(time.Time) error { return errors.ErrUnsupported }

func testLeasedWebSocket(t *testing.T, upstreamURL string) {
	t.Helper()
	var leasesClosed atomic.Int32
	service := &Service{AllowWebSocket: true, SigningSecret: []byte("a test signing secret")}
	service.Inspector = workspaceInspector(previewWorkspace{target: sandbox.PreviewTarget{
		TargetURL: &url.URL{Scheme: "http", Host: strings.TrimPrefix(upstreamURL, "http://")},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return deadlineUnsupportedConn{conn}, nil
		},
		Close: func() error { leasesClosed.Add(1); return nil },
	}})
	server := httptest.NewUnstartedServer(service.IsolatedOriginHandler())
	service.PreviewOrigin = "http://" + server.Listener.Addr().String()
	server.Start()
	defer server.Close()
	access, err := service.IssueAccess(t.Context(), testOwner, testSession, testPort)
	if err != nil || leasesClosed.Load() != 1 {
		t.Fatalf("issue access = %+v, %v, closed = %d", access, err, leasesClosed.Load())
	}
	dialer := websocket.Dialer{Subprotocols: []string{"vite-hmr"}, HandshakeTimeout: 3 * time.Second}
	address := "ws" + strings.TrimPrefix(access.URL, "http") + "hmr?token=vite"
	ws, response, err := dialer.DialContext(t.Context(), address, http.Header{
		"Origin": {service.PreviewOrigin}, "Cookie": {"session=client"}, "Authorization": {"Bearer client"},
		"X-Preview-Test": {"forwarded"},
	})
	if response != nil {
		defer response.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ws.Close() }()
	assertProtectedResponse(t, response.Header)
	if ws.Subprotocol() != "vite-hmr" {
		t.Errorf("WebSocket subprotocol = %q", ws.Subprotocol())
	}
	if err := ws.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []int{websocket.TextMessage, websocket.BinaryMessage} {
		if err := ws.WriteMessage(kind, []byte("hot update")); err != nil {
			t.Fatal(err)
		}
		gotKind, data, err := ws.ReadMessage()
		if err != nil || gotKind != kind || string(data) != "hot update" {
			t.Fatalf("WebSocket echo = %d, %q, %v", gotKind, data, err)
		}
	}
	if err := ws.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "done")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
		t.Errorf("WebSocket close = %v", err)
	}
}

func testUnavailableWebSocket(t *testing.T, upstream string, enabled bool) {
	t.Helper()
	service := testService(t, upstream)
	service.AllowWebSocket = enabled
	path := sessionPath(ownerSession{testOwner, testSession, testPort})
	req := testRequest(t, http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: "shinona", Value: testOwner})
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	response := httptest.NewRecorder()
	service.ProxyHandler(testRequireUser).ServeHTTP(response, req)
	if response.Code != http.StatusNotImplemented || !strings.Contains(response.Body.String(), "HTTP-only") {
		t.Errorf("WebSocket fallback = %d, %q", response.Code, response.Body)
	}
}

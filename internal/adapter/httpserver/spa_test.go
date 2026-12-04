package httpserver

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
)

func testSPAFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":                              {Data: []byte("<!doctype html><title>Shinona</title>")},
		"favicon-32.webp":                         {Data: []byte("webp-icon-bytes")},
		"assets/app-123.js":                       {Data: []byte("console.log('shinona');")},
		"assets/style-123.css":                    {Data: []byte("body { color: #000; }")},
		"assets/_plugin-vue_export-helper-abc.js": {Data: []byte("export default (c) => c;")},
		"assets/arrow-frame-quickjs.wasm-xyz.gz":  {Data: []byte{0x1f, 0x8b, 0x08, 0x00}},
		"assets/font.woff2":                       {Data: []byte("woff2-bytes")},
		".vite/manifest.json":                     {Data: []byte(`{"index.html":{}}`)},
	}
}

func newTestSPARouter(t *testing.T, assets fs.FS) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.RedirectTrailingSlash = false
	router.HandleMethodNotAllowed = true
	router.GET("/auth/session", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"user": nil})
	})
	if err := RegisterSPA(router, assets); err != nil {
		t.Fatalf("RegisterSPA: %v", err)
	}
	return router
}

func performSPARequest(handler http.Handler, method, target string, headers ...[2]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	for _, header := range headers {
		req.Header.Set(header[0], header[1])
	}
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	return resp
}

func TestRegisterSPANilAndMissingIndex(t *testing.T) {
	router := newTestSPARouter(t, nil)
	if resp := performSPARequest(router, http.MethodGet, "/"); resp.Code != http.StatusNotFound {
		t.Fatalf("nil assets GET / = %d, want 404", resp.Code)
	}

	gin.SetMode(gin.TestMode)
	emptyRouter := gin.New()
	if err := RegisterSPA(emptyRouter, fstest.MapFS{}); err == nil {
		t.Fatal("RegisterSPA accepted filesystem without index.html")
	}
}

func TestSPAServesIndexAndHistoryRoutes(t *testing.T) {
	router := newTestSPARouter(t, testSPAFS())
	const wantBody = "<!doctype html><title>Shinona</title>"

	for _, target := range []string{"/", "/index.html", "/login", "/sessions/abc-123", "/projects/sandbox/default", "/settings", "/admin/users"} {
		resp := performSPARequest(router, http.MethodGet, target)
		if resp.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", target, resp.Code)
		}
		if got := resp.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Fatalf("GET %s Content-Type = %q", target, got)
		}
		if got := resp.Header().Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("GET %s Cache-Control = %q", target, got)
		}
		if got := resp.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("GET %s X-Content-Type-Options = %q", target, got)
		}
		if resp.Header().Get("ETag") == "" {
			t.Fatalf("GET %s missing ETag", target)
		}
		if resp.Body.String() != wantBody {
			t.Fatalf("GET %s body = %q, want %q", target, resp.Body.String(), wantBody)
		}
	}

	etag := performSPARequest(router, http.MethodGet, "/").Header().Get("ETag")
	notModified := performSPARequest(router, http.MethodGet, "/", [2]string{"If-None-Match", etag})
	if notModified.Code != http.StatusNotModified || notModified.Body.Len() != 0 {
		t.Fatalf("If-None-Match GET / = %d (%q), want 304 empty", notModified.Code, notModified.Body.String())
	}

	headIndex := performSPARequest(router, http.MethodHead, "/")
	if headIndex.Code != http.StatusOK || headIndex.Body.Len() != 0 || headIndex.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("HEAD / = %d type=%q body=%q", headIndex.Code, headIndex.Header().Get("Content-Type"), headIndex.Body.String())
	}
}

func TestSPAServesStaticAssets(t *testing.T) {
	router := newTestSPARouter(t, testSPAFS())

	cases := []struct {
		target       string
		contentType  string
		cacheControl string
		bodyContains string
	}{
		{"/assets/app-123.js", "text/javascript; charset=utf-8", immutableCacheControl, "console.log('shinona');"},
		{"/assets/_plugin-vue_export-helper-abc.js", "text/javascript; charset=utf-8", immutableCacheControl, "export default"},
		{"/assets/style-123.css", "text/css; charset=utf-8", immutableCacheControl, "body { color: #000; }"},
		{"/assets/font.woff2", "font/woff2", immutableCacheControl, "woff2-bytes"},
		{"/assets/arrow-frame-quickjs.wasm-xyz.gz", "application/gzip", immutableCacheControl, "\x1f\x8b\x08\x00"},
		{"/favicon-32.webp?v=3", "image/webp", staticCacheControl, "webp-icon-bytes"},
	}

	for _, tc := range cases {
		resp := performSPARequest(router, http.MethodGet, tc.target)
		if resp.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", tc.target, resp.Code)
		}
		if got := resp.Header().Get("Content-Type"); got != tc.contentType {
			t.Fatalf("GET %s Content-Type = %q, want %q", tc.target, got, tc.contentType)
		}
		if got := resp.Header().Get("Cache-Control"); got != tc.cacheControl {
			t.Fatalf("GET %s Cache-Control = %q, want %q", tc.target, got, tc.cacheControl)
		}
		if got := resp.Header().Get("Content-Encoding"); got != "" {
			t.Fatalf("GET %s Content-Encoding = %q, want empty", tc.target, got)
		}
		if !strings.Contains(resp.Body.String(), tc.bodyContains) {
			t.Fatalf("GET %s body = %q, want substring %q", tc.target, resp.Body.String(), tc.bodyContains)
		}
	}

	headAsset := performSPARequest(router, http.MethodHead, "/assets/app-123.js")
	if headAsset.Code != http.StatusOK || headAsset.Body.Len() != 0 || headAsset.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
		t.Fatalf("HEAD asset = %d type=%q body=%q", headAsset.Code, headAsset.Header().Get("Content-Type"), headAsset.Body.String())
	}
}

func TestSPANotFoundMethodsAndRegisteredRoutes(t *testing.T) {
	router := newTestSPARouter(t, testSPAFS())

	notFoundTargets := [][2]string{
		{http.MethodGet, "/assets/missing.js"},
		{http.MethodGet, "/assets"},
		{http.MethodGet, "/assets/"},
		{http.MethodGet, "/favicon.ico"},
		{http.MethodGet, "/.vite/manifest.json"},
		{http.MethodGet, "/.well-known/openid-configuration"},
		{http.MethodGet, "/api/v1/missing"},
		{http.MethodPost, "/api/v1/missing"},
		{http.MethodGet, "/auth/missing"},
		{http.MethodPost, "/auth/missing"},
		{http.MethodGet, "/api"},
		{http.MethodGet, "/auth"},
	}
	for _, target := range notFoundTargets {
		resp := performSPARequest(router, target[0], target[1])
		if resp.Code != http.StatusNotFound {
			t.Fatalf("%s %s status = %d, want 404 (body=%q)", target[0], target[1], resp.Code, resp.Body.String())
		}
	}

	authSession := performSPARequest(router, http.MethodGet, "/auth/session")
	if authSession.Code != http.StatusOK || !strings.Contains(authSession.Body.String(), `"user":null`) {
		t.Fatalf("GET /auth/session = %d %s", authSession.Code, authSession.Body.String())
	}

	authWrongMethod := performSPARequest(router, http.MethodPost, "/auth/session")
	if authWrongMethod.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /auth/session = %d, want 405", authWrongMethod.Code)
	}

	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		resp := performSPARequest(router, method, "/login")
		if resp.Code != http.StatusMethodNotAllowed || resp.Header().Get("Allow") != "GET, HEAD" {
			t.Fatalf("%s /login = %d Allow=%q, want 405 GET, HEAD", method, resp.Code, resp.Header().Get("Allow"))
		}
	}
}

type nonSeekerFS struct{ fs fs.FS }

type nonSeekerFile struct {
	info fs.FileInfo
	r    io.Reader
	c    io.Closer
}

func (f nonSeekerFS) Open(name string) (fs.File, error) {
	file, err := f.fs.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return nonSeekerFile{info: info, r: file, c: file}, nil
}

func (f nonSeekerFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f nonSeekerFile) Read(p []byte) (int, error) { return f.r.Read(p) }
func (f nonSeekerFile) Close() error               { return f.c.Close() }

func TestSPAServesNonReadSeekerFS(t *testing.T) {
	router := newTestSPARouter(t, nonSeekerFS{fs: testSPAFS()})
	resp := performSPARequest(router, http.MethodGet, "/assets/app-123.js")
	if resp.Code != http.StatusOK || resp.Body.String() != "console.log('shinona');" {
		t.Fatalf("non-seeker GET /assets/app-123.js = %d %q", resp.Code, resp.Body.String())
	}
}

func TestSPANegotiatesPrecompressedAssets(t *testing.T) {
	const asset = "assets/app-123.js"
	assets := testSPAFS()
	assets[asset+".br"] = &fstest.MapFile{Data: []byte("brotli bytes")}
	assets[asset+".gz"] = &fstest.MapFile{Data: []byte("gzip bytes")}
	assets["index.html.br"] = &fstest.MapFile{Data: []byte("brotli index")}
	router := newTestSPARouter(t, assets)

	target := "/" + asset
	identity := performSPARequest(router, http.MethodGet, target)
	br := performSPARequest(router, http.MethodGet, target, [2]string{"Accept-Encoding", "gzip, br"})
	gzip := performSPARequest(router, http.MethodGet, target, [2]string{"Accept-Encoding", "gzip;q=0.8, br;q=0.1"})
	for _, test := range []struct {
		response *httptest.ResponseRecorder
		encoding string
		body     string
	}{
		{br, "br", "brotli bytes"},
		{gzip, "gzip", "gzip bytes"},
		{identity, "", "console.log('shinona');"},
	} {
		header := test.response.Header()
		if test.response.Code != http.StatusOK || header.Get("Content-Encoding") != test.encoding ||
			header.Get("Vary") != "Accept-Encoding" || test.response.Body.String() != test.body {
			t.Fatalf("%q response = %d %v %q", test.encoding, test.response.Code, header, test.response.Body.String())
		}
		etag := header.Get("ETag")
		if !strings.HasPrefix(etag, `"`) || !strings.HasSuffix(etag, `"`) {
			t.Fatalf("%q ETag = %q, want a strong validator", test.encoding, etag)
		}
	}
	if br.Header().Get("ETag") == gzip.Header().Get("ETag") || br.Header().Get("ETag") == identity.Header().Get("ETag") ||
		gzip.Header().Get("ETag") == identity.Header().Get("ETag") {
		t.Fatal("different representations share an ETag")
	}
	response := performSPARequest(router, http.MethodGet, target, [2]string{"Accept-Encoding", "br"},
		[2]string{"If-None-Match", br.Header().Get("ETag")})
	if response.Code != http.StatusNotModified || response.Body.Len() != 0 {
		t.Fatalf("Brotli conditional response = %d %q", response.Code, response.Body.String())
	}
	response = performSPARequest(router, http.MethodGet, target, [2]string{"Accept-Encoding", "gzip, br"},
		[2]string{"Range", "bytes=0-6"}, [2]string{"If-Range", identity.Header().Get("ETag")})
	if response.Code != http.StatusPartialContent || response.Header().Get("Content-Encoding") != "" ||
		response.Header().Get("Content-Range") != "bytes 0-6/23" || response.Body.String() != "console" {
		t.Fatalf("range returned %d %v %q", response.Code, response.Header(), response.Body.String())
	}
	response = performSPARequest(router, http.MethodGet, "/login", [2]string{"Accept-Encoding", "br"})
	if response.Code != http.StatusOK || response.Header().Get("Content-Encoding") != "br" ||
		response.Header().Get("Cache-Control") != indexCacheControl || response.Body.String() != "brotli index" {
		t.Fatalf("Brotli history fallback returned %d %v %q", response.Code, response.Header(), response.Body.String())
	}
}

package rest

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/workspace"
)

func TestWorkspaceEditMkdirAndDelete(t *testing.T) {
	ws := &fileTransferWorkspace{files: make(map[string][]byte), dirs: make(map[string]bool)}
	_, router, provider, session := workspaceFileRoutes(t, ws)
	base := "/sessions/" + session + "/workspace/"
	dir := map[string]string{"path": "docs"}
	created := perform(t, router, "alice", http.MethodPost, base+"mkdir", dir, http.StatusCreated)
	if result := decode[workspacePathResponse](t, created); result.Path != "docs" {
		t.Fatalf("mkdir = %+v", result)
	}
	edit := map[string]string{"path": "docs/readme.md", "content": "# Hello"}
	for _, content := range []string{"# Hello", "# Updated 世界", ""} {
		edit["content"] = content
		response := perform(t, router, "alice", http.MethodPut, base+"file", edit, http.StatusOK)
		if got := decode[workspacePathResponse](t, response).Path; got != edit["path"] {
			t.Errorf("edited path = %q", got)
		}
		checkDownload(t, perform(t, router, "alice", http.MethodGet, base+"raw?path="+edit["path"], nil, 200),
			"text/markdown", "inline", "readme.md", []byte(content))
	}
	response := perform(t, router, "alice", http.MethodDelete, base+"file?path="+edit["path"], nil, http.StatusNoContent)
	if response.Body.Len() != 0 {
		t.Errorf("delete response body = %q", response.Body)
	}
	checkCode(t, perform(t, router, "alice", http.MethodGet, base+"raw?path="+edit["path"], nil, 400), "WORKSPACE_INVALID_PATH")
	if provider.opens != 5 || provider.inspections != 4 {
		t.Fatalf("workspace writes = %d, reads = %d", provider.opens, provider.inspections)
	}
	checkCode(t, perform(t, router, "alice", http.MethodPost, base+"mkdir", map[string]string{"path": "../bad"}, 400),
		"WORKSPACE_INVALID_PATH")
	edit["content"] = strings.Repeat("x", workspace.MaxEditableTextBytes+1)
	checkCode(t, perform(t, router, "alice", http.MethodPut, base+"file", edit, 413), "FILE_TOO_LARGE")
	delete(edit, "content")
	checkCode(t, perform(t, router, "alice", http.MethodPut, base+"file", edit, 400), "INVALID_JSON")
}

func TestWorkspaceMultipartUpload(t *testing.T) {
	ws := &fileTransferWorkspace{files: make(map[string][]byte), dirs: map[string]bool{"imports": true}}
	_, router, _, session := workspaceFileRoutes(t, ws)
	base := "/sessions/" + session + "/workspace/"
	// A full-size file also verifies that the JSON body limit does not apply.
	binary := bytes.Repeat([]byte{0, 0xff, 0x80, '\n'}, workspace.MaxUploadBytes/4)
	req := uploadRequest(t, "alice", base+"upload", "report.bin", binary, nil)
	req.Header.Set("Origin", "http://example.com")
	checkUploadedPaths(t, serve(t, router, req, http.StatusCreated), "report.bin")
	checkDownload(t, perform(t, router, "alice", http.MethodGet, base+"raw?path=report.bin", nil, 200),
		"application/octet-stream", "attachment", "report.bin", binary)

	archive := workspaceZIP(t, "nested/readme.txt", "from ZIP")
	for _, extract := range []string{"true", "1"} {
		fields := map[string]string{"dir": "imports", "extract": extract}
		req = uploadRequest(t, "alice", base+"upload", "bundle.zip", archive, fields)
		checkUploadedPaths(t, serve(t, router, req, http.StatusCreated), "imports/nested/readme.txt")
		if got := string(ws.files["imports/nested/readme.txt"]); got != "from ZIP" {
			t.Errorf("extracted file = %q", got)
		}
	}
	req = uploadRequest(t, "alice", base+"upload", "bad.zip", []byte("bad"), map[string]string{"extract": "true"})
	checkCode(t, serve(t, router, req, 400), "INVALID_ARCHIVE")
	req = uploadRequest(t, "alice", base+"upload", "bad.txt", []byte("bad"), map[string]string{"dir": "../outside"})
	checkCode(t, serve(t, router, req, 400), "WORKSPACE_INVALID_PATH")
	req = uploadRequest(t, "alice", base+"upload", "big.bin", make([]byte, workspace.MaxUploadBytes+1), nil)
	checkCode(t, serve(t, router, req, 413), "FILE_TOO_LARGE")
	req = uploadRequest(t, "alice", base+"upload", "file.txt", nil, map[string]string{"dir": strings.Repeat("x", maxUploadRequestBytes)})
	req.ContentLength = -1
	checkCode(t, serve(t, router, req, 413), "FILE_TOO_LARGE")
	req = uploadRequest(t, "alice", base+"upload", "file.txt", nil, nil)
	body := req.Body
	defer body.Close()
	req.Body = io.NopCloser(io.MultiReader(body, strings.NewReader(strings.Repeat("x", maxUploadRequestBytes))))
	req.ContentLength = -1
	checkCode(t, serve(t, router, req, 413), "FILE_TOO_LARGE")
}

func TestWorkspaceFileDownloadHeaders(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	archive := workspaceTarGzip(t, "./photo.png", png)
	ws := &fileTransferWorkspace{files: map[string][]byte{
		"photo.png": png, "graphic.svg": []byte("<svg/>"), "page.html": []byte("<html></html>"),
		"code.js": []byte("console.log(1)"), "page.xml": []byte("<?xml version=\"1.0\"?><doc/>"),
		"archive-fixture:.": archive,
	}}
	_, router, _, session := workspaceFileRoutes(t, ws)
	base := "/sessions/" + session + "/workspace/"
	for _, tc := range []struct{ name, query, mediaType, disposition string }{
		{"photo.png", "", "image/png", "inline"},
		{"photo.png", "&download=1", "image/png", "attachment"},
		{"graphic.svg", "", "image/svg+xml", "attachment"},
		{"page.html", "", "text/html", "attachment"},
		{"code.js", "", "text/javascript", "attachment"},
		{"page.xml", "", "text/xml", "attachment"},
	} {
		response := perform(t, router, "alice", http.MethodGet, base+"raw?path="+tc.name+tc.query, nil, 200)
		checkDownload(t, response, tc.mediaType, tc.disposition, tc.name, ws.files[tc.name])
	}
	response := perform(t, router, "alice", http.MethodGet, base+"archive", nil, 200)
	checkDownload(t, response, "application/gzip", "attachment", "workspace.tar.gz", archive)
	if got := response.Header().Get("Content-Disposition"); got != `attachment; filename="workspace.tar.gz"` {
		t.Errorf("archive Content-Disposition = %q", got)
	}
}

func TestWorkspaceFileRouteProtection(t *testing.T) {
	_, router, provider, session := workspaceFileRoutes(t, &fileTransferWorkspace{})
	base := "/sessions/" + session + "/workspace/"
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPut, "file", map[string]string{"path": "private.txt", "content": "bad"}},
		{http.MethodPost, "mkdir", map[string]string{"path": "dir"}},
		{http.MethodDelete, "file?path=private.txt", nil},
		{http.MethodGet, "raw?path=private.txt", nil},
		{http.MethodGet, "archive", nil},
	} {
		checkCode(t, perform(t, router, "bob", tc.method, base+tc.path, tc.body, 404), "SESSION_NOT_FOUND")
	}
	req := uploadRequest(t, "bob", base+"upload", "file.txt", []byte("bad"), nil)
	checkCode(t, serve(t, router, req, 404), "SESSION_NOT_FOUND")
	req = uploadRequest(t, "alice", base+"upload", "file.txt", []byte("bad"), nil)
	req.Header.Set("Origin", "https://other.example.test")
	checkCode(t, serve(t, router, req, 403), "CROSS_ORIGIN_REQUEST")
	if provider.opens != 0 || provider.inspections != 0 {
		t.Fatal("unauthorized requests reached the workspace")
	}
}

func uploadRequest(t *testing.T, owner, path, filename string, data []byte, fields map[string]string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	for name, value := range fields {
		if err := writer.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	closeArchiveWriter(t, writer)
	ctx := auth.WithUser(t.Context(), auth.User{ID: owner})
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, Prefix+path, &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	return request
}

func checkUploadedPaths(t *testing.T, response *httptest.ResponseRecorder, want ...string) {
	t.Helper()
	got := decode[struct{ Paths []string }](t, response).Paths
	if !slices.Equal(got, want) {
		t.Fatalf("upload paths = %v, want %v", got, want)
	}
}

func checkDownload(t *testing.T, response *httptest.ResponseRecorder, mediaType, disposition, filename string, data []byte) {
	t.Helper()
	header := response.Header()
	actualType, _, err := mime.ParseMediaType(header.Get("Content-Type"))
	if err != nil || actualType != mediaType {
		t.Errorf("Content-Type = %q, want %q", header.Get("Content-Type"), mediaType)
	}
	kind, params, err := mime.ParseMediaType(header.Get("Content-Disposition"))
	if err != nil || kind != disposition || params["filename"] != filename {
		t.Errorf("Content-Disposition = %q, want %s and filename %q", header.Get("Content-Disposition"), disposition, filename)
	}
	if header.Get("Cache-Control") != "no-store" || header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("unsafe download headers = %v", header)
	}
	if !bytes.Equal(response.Body.Bytes(), data) {
		t.Errorf("download body differs from expected %d bytes (got %d)", len(data), response.Body.Len())
	}
}

func workspaceZIP(t *testing.T, member, contents string) []byte {
	t.Helper()
	var data bytes.Buffer
	writer := zip.NewWriter(&data)
	file, err := writer.Create(member)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(file, contents); err != nil {
		t.Fatal(err)
	}
	closeArchiveWriter(t, writer)
	return data.Bytes()
}

func workspaceTarGzip(t *testing.T, member string, contents []byte) []byte {
	t.Helper()
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	writer := tar.NewWriter(gz)
	if err := writer.WriteHeader(&tar.Header{Name: member, Mode: 0o644, Size: int64(len(contents))}); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(contents); err != nil {
		t.Fatal(err)
	}
	closeArchiveWriter(t, writer)
	closeArchiveWriter(t, gz)
	return data.Bytes()
}

func closeArchiveWriter(t *testing.T, writer io.Closer) {
	t.Helper()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
}

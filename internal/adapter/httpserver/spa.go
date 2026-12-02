package httpserver

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	spaIndexFile          = "index.html"
	immutableCacheControl = "public, max-age=31536000, immutable"
	staticCacheControl    = "public, max-age=3600"
	indexCacheControl     = "no-cache"
)

var staticMediaTypes = map[string]string{
	".css":   "text/css; charset=utf-8",
	".eot":   "application/vnd.ms-fontobject",
	".gz":    "application/gzip",
	".html":  "text/html; charset=utf-8",
	".ico":   "image/x-icon",
	".js":    "text/javascript; charset=utf-8",
	".json":  "application/json; charset=utf-8",
	".mjs":   "text/javascript; charset=utf-8",
	".png":   "image/png",
	".svg":   "image/svg+xml",
	".ttf":   "font/ttf",
	".wasm":  "application/wasm",
	".webp":  "image/webp",
	".woff":  "font/woff",
	".woff2": "font/woff2",
}

type spaHandler struct {
	assets    fs.FS
	indexHTML []byte
	indexETag string
}

// RegisterSPA mounts the static asset and HTML5 history fallback handler on router.
// When assets is nil, no fallback routes are added.
func RegisterSPA(router *gin.Engine, assets fs.FS) error {
	if assets == nil {
		return nil
	}
	indexHTML, err := fs.ReadFile(assets, spaIndexFile)
	if err != nil {
		return fmt.Errorf("read embedded %s: %w", spaIndexFile, err)
	}
	sum := sha256.Sum256(indexHTML)
	handler := &spaHandler{
		assets:    assets,
		indexHTML: indexHTML,
		indexETag: fmt.Sprintf(`"%x"`, sum[:16]),
	}
	router.NoRoute(handler.serve)
	return nil
}

func (h *spaHandler) serve(c *gin.Context) {
	cleaned := path.Clean("/" + c.Request.URL.Path)
	if isNonSPAPath(cleaned) {
		http.NotFound(c.Writer, c.Request)
		return
	}
	if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
		c.Writer.Header().Set("Allow", "GET, HEAD")
		http.Error(c.Writer, "405 method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rel := strings.TrimPrefix(cleaned, "/")
	if rel == "" || rel == spaIndexFile {
		h.serveIndex(c.Writer, c.Request)
		return
	}
	if h.serveStaticFile(c.Writer, c.Request, cleaned, rel) {
		return
	}
	if isStaticMissingPath(cleaned) {
		http.NotFound(c.Writer, c.Request)
		return
	}
	h.serveIndex(c.Writer, c.Request)
}

func (h *spaHandler) serveIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", indexCacheControl)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", h.indexETag)
	http.ServeContent(w, r, spaIndexFile, time.Time{}, bytes.NewReader(h.indexHTML))
}

func (h *spaHandler) serveStaticFile(w http.ResponseWriter, r *http.Request, cleaned, rel string) bool {
	if !fs.ValidPath(rel) {
		return false
	}
	file, err := h.assets.Open(rel)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil || info.IsDir() {
		return false
	}
	content, err := readSeekerContent(file)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return true
	}

	if mediaType := mediaTypeForFile(info.Name()); mediaType != "" {
		w.Header().Set("Content-Type", mediaType)
	}
	cacheControl := staticCacheControl
	if strings.HasPrefix(cleaned, "/assets/") {
		cacheControl = immutableCacheControl
	}
	w.Header().Set("Cache-Control", cacheControl)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, info.Name(), info.ModTime(), content)
	return true
}

func readSeekerContent(file fs.File) (io.ReadSeeker, error) {
	if seeker, ok := file.(io.ReadSeeker); ok {
		return seeker, nil
	}
	body, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(body), nil
}

func mediaTypeForFile(name string) string {
	ext := strings.ToLower(path.Ext(name))
	if mediaType, ok := staticMediaTypes[ext]; ok {
		return mediaType
	}
	return mime.TypeByExtension(ext)
}

func isNonSPAPath(cleaned string) bool {
	if cleaned == "/api" || strings.HasPrefix(cleaned, "/api/") ||
		cleaned == "/auth" || strings.HasPrefix(cleaned, "/auth/") ||
		cleaned == "/preview" || strings.HasPrefix(cleaned, "/preview/") {
		return true
	}
	for segment := range strings.SplitSeq(strings.TrimPrefix(cleaned, "/"), "/") {
		if strings.HasPrefix(segment, ".") {
			return true
		}
	}
	return false
}

func isStaticMissingPath(cleaned string) bool {
	return cleaned == "/assets" || strings.HasPrefix(cleaned, "/assets/") || path.Ext(cleaned) != ""
}

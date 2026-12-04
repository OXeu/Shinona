package httpserver

import (
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/OXeu/center-common/httpassets"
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

// RegisterSPA mounts the static asset and HTML5 history fallback handler on router.
// When assets is nil, no fallback routes are added.
func RegisterSPA(router *gin.Engine, assets fs.FS) error {
	if assets == nil {
		return nil
	}
	if _, err := fs.ReadFile(assets, spaIndexFile); err != nil {
		return fmt.Errorf("read embedded %s: %w", spaIndexFile, err)
	}
	router.NoRoute(func(c *gin.Context) { serveSPA(c, assets) })
	return nil
}

func serveSPA(c *gin.Context, assets fs.FS) {
	cleaned := path.Clean("/" + c.Request.URL.Path)
	if isNonSPAPath(cleaned) {
		http.NotFound(c.Writer, c.Request)
		return
	}
	if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
		c.Header("Allow", "GET, HEAD")
		http.Error(c.Writer, "405 method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(cleaned, "/")
	cache := indexCacheControl
	if name == "" {
		name = spaIndexFile
	}
	if name != spaIndexFile {
		switch {
		case assetExists(assets, name):
			cache = staticCacheControl
			if strings.HasPrefix(cleaned, "/assets/") {
				cache = immutableCacheControl
			}
		case isStaticMissingPath(cleaned):
			http.NotFound(c.Writer, c.Request)
			return
		default:
			name = spaIndexFile
		}
	}
	c.Header("Cache-Control", cache)
	c.Header("X-Content-Type-Options", "nosniff")
	serveAsset(c, assets, name)
}

func assetExists(assets fs.FS, name string) bool {
	info, err := fs.Stat(assets, name)
	return err == nil && !info.IsDir()
}

func serveAsset(c *gin.Context, assets fs.FS, name string) {
	request, writer := c.Request, c.Writer
	defer func() { c.Request, c.Writer = request, writer }()

	ext := strings.ToLower(path.Ext(name))
	mediaType := staticMediaTypes[ext]
	if mediaType == "" {
		mediaType = mime.TypeByExtension(ext)
	}
	if mediaType != "" {
		c.Writer = assetResponseWriter{ResponseWriter: c.Writer, mediaType: mediaType}
	}

	// The shared server serves gzip and handles validators and ranges. Select
	// Brotli here when preferred and expose that sidecar as the requested file.
	if c.GetHeader("Range") == "" && len(c.Request.Header.Values("Accept-Encoding")) > 0 {
		br, gzip := assetEncodingQuality(c.Request.Header.Values("Accept-Encoding"))
		request := c.Request.Clone(c.Request.Context())
		request.Header.Del("Accept-Encoding")
		switch {
		case br > 0 && (br >= gzip || !assetExists(assets, name+".gz")) && assetExists(assets, name+".br"):
			assets = brotliAssetFS{FS: assets, name: name}
			c.Header("Content-Encoding", "br")
		case gzip > 0:
			request.Header.Set("Accept-Encoding", "gzip")
		}
		c.Request = request
	}
	httpassets.ServeFile(c, assets, name)
}

type brotliAssetFS struct {
	fs.FS
	name string
}

func (f brotliAssetFS) ReadFile(name string) ([]byte, error) {
	if name == f.name {
		name += ".br"
	}
	return fs.ReadFile(f.FS, name)
}

type assetResponseWriter struct {
	gin.ResponseWriter
	mediaType string
}

func (w assetResponseWriter) WriteHeader(status int) {
	if (status == http.StatusOK || status == http.StatusPartialContent) &&
		!strings.HasPrefix(w.Header().Get("Content-Type"), "multipart/byteranges") {
		w.Header().Set("Content-Type", w.mediaType)
	}
	w.ResponseWriter.WriteHeader(status)
}

func assetEncodingQuality(headers []string) (br, gzip float64) {
	br, gzip, wildcard := -1.0, -1.0, 0.0
	for _, header := range headers {
		for item := range strings.SplitSeq(header, ",") {
			name, params, _ := strings.Cut(item, ";")
			quality := encodingQuality(params)
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "br":
				br = quality
			case "gzip":
				gzip = quality
			case "*":
				wildcard = quality
			}
		}
	}
	if br < 0 {
		br = wildcard
	}
	if gzip < 0 {
		gzip = wildcard
	}
	return br, gzip
}

func encodingQuality(params string) float64 {
	for param := range strings.SplitSeq(params, ";") {
		key, value, _ := strings.Cut(param, "=")
		if strings.EqualFold(strings.TrimSpace(key), "q") {
			quality, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err == nil && quality >= 0 && quality <= 1 {
				return quality
			}
			return 0
		}
	}
	return 1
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

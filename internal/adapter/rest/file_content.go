package rest

import (
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

func writeFileContent(c *gin.Context, name, contentType string, size int64, inline bool, reader io.Reader) error {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType, params = "application/octet-stream", nil
	}
	disposition := "attachment"
	if inline && safeInlineMediaType(mediaType) {
		disposition = "inline"
	}
	c.Header("Content-Type", mime.FormatMediaType(mediaType, params))
	c.Header("Content-Disposition", fileDisposition(disposition, name))
	c.Header("Content-Length", strconv.FormatInt(size, 10))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "no-store")
	c.Status(http.StatusOK)
	_, err = io.Copy(c.Writer, reader)
	return err
}

func fileDisposition(disposition, name string) string {
	header := mime.FormatMediaType(disposition, map[string]string{"filename": name})
	prefix := disposition + "; filename="
	if value, ok := strings.CutPrefix(header, prefix); ok && !strings.HasPrefix(value, `"`) {
		return prefix + `"` + value + `"`
	}
	return header
}

func safeInlineMediaType(mediaType string) bool {
	switch mediaType {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "application/pdf",
		"text/plain", "text/csv", "text/markdown", "application/json":
		return true
	default:
		return false
	}
}

func (r *handler) finishFileContent(c *gin.Context, err error) {
	if err == nil {
		return
	}
	if c.Writer.Written() {
		r.logger.Debug("stream file response", "error", err)
		return
	}
	c.Header("Content-Length", "")
	c.Header("Content-Disposition", "")
	writeError(c, r.apiError(err))
}

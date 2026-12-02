package rest

import (
	"cmp"
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/workspace"
)

// Bound the entire request, including multipart headers and fields. With this
// memory limit the parser can keep all file parts in memory.
const maxUploadRequestBytes = workspace.MaxUploadBytes + (1 << 20)

func (r *handler) uploadWorkspaceFiles(c *gin.Context) {
	mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || mediaType != "multipart/form-data" {
		reject(c, http.StatusUnsupportedMediaType, "MULTIPART_REQUIRED", "A multipart/form-data body is required.")
		return
	}
	if c.Request.ContentLength > maxUploadRequestBytes {
		writeError(c, r.workspaceError(workspace.ErrTooLarge))
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxUploadRequestBytes)
	err = c.Request.ParseMultipartForm(maxUploadRequestBytes)
	form := c.Request.MultipartForm
	if form != nil {
		defer func() {
			if err := form.RemoveAll(); err != nil {
				r.logger.Warn("remove workspace upload files", "error", err)
			}
		}()
	}
	if err == nil {
		// Multipart parsing stops at the closing boundary. Count any trailing
		// bytes toward the request limit as well.
		_, err = io.Copy(io.Discard, c.Request.Body)
	}
	if err != nil {
		if _, oversized := errors.AsType[*http.MaxBytesError](err); oversized || errors.Is(err, multipart.ErrMessageTooLarge) {
			writeError(c, r.workspaceError(workspace.ErrTooLarge))
		} else {
			reject(c, http.StatusBadRequest, "INVALID_MULTIPART", "Invalid multipart body.")
		}
		return
	}

	files := form.File["file"]
	if len(files) != 1 {
		reject(c, http.StatusBadRequest, "INVALID_MULTIPART", "One file part is required.")
		return
	}
	r.saveWorkspaceUpload(c, files[0])
}

func (r *handler) saveWorkspaceUpload(c *gin.Context, file *multipart.FileHeader) {
	data, err := readWorkspaceUpload(file)
	if err != nil {
		writeError(c, r.workspaceError(err))
		return
	}
	dir := cmp.Or(c.Request.PostFormValue("dir"), ".")
	extract := c.Request.PostFormValue("extract")
	var paths []string
	err = r.changeWorkspace(c.Request.Context(), c.Param("id"), func(ctx context.Context, repo workspace.Repository) error {
		var err error
		paths, err = repo.UploadFile(ctx, dir, file.Filename, data, extract == "true" || extract == "1")
		return err
	})
	if err != nil {
		writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"paths": paths})
}

func readWorkspaceUpload(file *multipart.FileHeader) ([]byte, error) {
	if file.Size > workspace.MaxUploadBytes {
		return nil, workspace.ErrTooLarge
	}
	reader, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(reader)
}

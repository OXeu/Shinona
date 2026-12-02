package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/OXeu/shinona/internal/sandbox"
)

const (
	MaxEditableTextBytes    = 512 << 10
	MaxUploadBytes          = 16 << 20
	MaxRawDownloadBytes     = 16 << 20
	MaxArchiveDownloadBytes = 32 << 20
)

var (
	ErrTooLarge = errors.New("workspace file exceeds size limit")
	ErrArchive  = errors.New("invalid workspace archive")
)

type RawFile struct {
	Name      string
	Path      string
	MediaType string
	Data      []byte
	Size      int64
}

// WriteTextFile creates or updates a UTF-8 file in an existing directory.
func (r Repository) WriteTextFile(ctx context.Context, name, content string) error {
	if !validPath(name) {
		return ErrPath
	}
	if len(content) > MaxEditableTextBytes {
		return ErrTooLarge
	}
	if !utf8.ValidString(content) {
		return ErrBinary
	}
	return r.writeFile(ctx, name, []byte(content))
}

// UploadFile writes a file or extracts an archive into an existing directory.
// The returned paths are relative to the workspace root.
func (r Repository) UploadFile(ctx context.Context, folder, filename string, data []byte, extractArchive bool) ([]string, error) {
	if folder != "." && !validPath(folder) {
		return nil, ErrPath
	}
	if !validPath(filename) || strings.ContainsAny(filename, `/\`) || archiveDrivePath(filename) {
		return nil, ErrPath
	}
	if len(data) > MaxUploadBytes {
		return nil, ErrTooLarge
	}
	if extractArchive {
		return r.extractArchive(ctx, folder, filename, data)
	}

	name := path.Join(folder, filename)
	if !validPath(name) {
		return nil, ErrPath
	}
	if err := r.writeFile(ctx, name, data); err != nil {
		return nil, err
	}
	return []string{name}, nil
}

// ReadRawFile reads a regular file as bytes from the workspace.
func (r Repository) ReadRawFile(ctx context.Context, name string, maxBytes int64) (RawFile, error) {
	if !validPath(name) {
		return RawFile{}, ErrPath
	}
	data, err := r.download(ctx, stageRawFile, name, maxBytes, MaxRawDownloadBytes)
	if err != nil {
		return RawFile{}, err
	}
	return RawFile{Name: path.Base(name), Path: name, MediaType: DetectMediaType(name, data), Data: data, Size: int64(len(data))}, nil
}

// DownloadArchive produces a gzip-compressed tar archive of a file or directory.
func (r Repository) DownloadArchive(ctx context.Context, targetPath string, maxBytes int64) (RawFile, error) {
	if targetPath != "." && !validPath(targetPath) {
		return RawFile{}, ErrPath
	}
	data, err := r.download(ctx, stageDownloadArchive, targetPath, maxBytes, MaxArchiveDownloadBytes)
	if err != nil {
		return RawFile{}, err
	}
	name := path.Base(targetPath)
	if targetPath == "." {
		name = "workspace"
	}
	return RawFile{Name: name + ".tar.gz", Path: targetPath, MediaType: "application/gzip", Data: data, Size: int64(len(data))}, nil
}

// CreateDirectory creates a directory and any missing parents in the workspace.
func (r Repository) CreateDirectory(ctx context.Context, name string) error {
	if !validPath(name) {
		return ErrPath
	}
	_, err := r.runFileIO(ctx, createWorkspaceDirectories, name)
	return err
}

// DeletePath removes a file or directory. A final symlink is removed as a link.
func (r Repository) DeletePath(ctx context.Context, name string) error {
	if !validPath(name) {
		return ErrPath
	}
	_, err := r.runFileIO(ctx, deleteWorkspacePath, path.Dir(name), path.Base(name))
	return err
}

// DetectMediaType uses a known file extension or sniffs the content when the
// extension is unrecognized.
func DetectMediaType(name string, data []byte) string {
	if mediaType, ok := fileMediaTypes[strings.ToLower(path.Ext(name))]; ok {
		return mediaType
	}
	return http.DetectContentType(data)
}

var fileMediaTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".webp": "image/webp",
	".gif":  "image/gif",
	".svg":  "image/svg+xml",
	".pdf":  "application/pdf",
	".csv":  "text/csv",
	".md":   "text/markdown",
	".json": "application/json",
	".txt":  "text/plain",
	".html": "text/html",
	".css":  "text/css",
	".js":   "text/javascript",
	".ts":   "text/typescript",
	".zip":  "application/zip",
	".gz":   "application/gzip",
	".tgz":  "application/gzip",
	".tar":  "application/x-tar",
}

// Both providers' file APIs preserve bytes but cap each transfer at MaxFileBytes.
// Keep partial writes private and publish the completed file with a rename.
func (r Repository) writeFile(ctx context.Context, name string, data []byte) error {
	dir, base := path.Dir(name), path.Base(name)
	stage, err := r.newFileStage(ctx, prepareFileWrite, dir, base)
	if err != nil {
		return err
	}
	defer r.removeFileStage(ctx, stage)

	partSize := sandbox.MaxFileBytes
	for index := range max(1, (len(data)+partSize-1)/partSize) {
		start := index * partSize
		if err := r.workspace.WriteFile(ctx, transferPart(stage, index), data[start:min(start+partSize, len(data))]); err != nil {
			return err
		}
	}
	_, err = r.runFileIO(ctx, publishFileWrite, dir, base, stage)
	return err
}

func (r Repository) download(ctx context.Context, script, name string, maxBytes, limit int64) ([]byte, error) {
	if maxBytes <= 0 || maxBytes > limit {
		maxBytes = limit
	}
	stage, err := r.newFileStage(ctx, resolveDirectory+makeFileStage, ".")
	if err != nil {
		return nil, err
	}
	defer r.removeFileStage(ctx, stage)

	output, err := r.runFileIO(ctx, script, path.Dir(name), path.Base(name), stage,
		strconv.FormatInt(maxBytes, 10), strconv.Itoa(sandbox.MaxFileBytes))
	if err != nil {
		return nil, err
	}
	size, err := strconv.Atoi(strings.TrimSuffix(output, "\n"))
	if err != nil || size < 0 {
		return nil, errors.New("invalid workspace download size")
	}
	if int64(size) > maxBytes {
		return nil, ErrTooLarge
	}
	return r.readFileParts(ctx, stage, size)
}

func (r Repository) readFileParts(ctx context.Context, stage string, size int) ([]byte, error) {
	data := make([]byte, 0, size)
	for index := 0; len(data) < size; index++ {
		part, err := r.workspace.ReadFile(ctx, transferPart(stage, index))
		if err != nil {
			return nil, err
		}
		if len(part) != min(sandbox.MaxFileBytes, size-len(data)) {
			return nil, errors.New("incomplete workspace download")
		}
		data = append(data, part...)
	}
	return data, nil
}

func transferPart(stage string, index int) string {
	return fmt.Sprintf("%s/part-%04d", stage, index)
}

func (r Repository) newFileStage(ctx context.Context, script string, args ...string) (string, error) {
	output, err := r.runFileIO(ctx, script, args...)
	if err != nil {
		return "", err
	}
	stage := strings.TrimSuffix(output, "\n")
	base := path.Base(stage)
	// Physical paths can be longer than the user-supplied path.
	if !fs.ValidPath(stage) || strings.ContainsRune(stage, 0) || strings.Contains("/"+stage+"/", "/.git/") ||
		!strings.HasPrefix(base, fileStagePrefix) || len(base) != len(fileStagePrefix)+10 {
		return "", errors.New("invalid workspace transfer directory")
	}
	return stage, nil
}

func (r Repository) removeFileStage(ctx context.Context, stage string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sandbox.DefaultCleanupTimeout)
	defer cancel()
	_, _ = r.runFileIO(ctx, deleteWorkspacePath, path.Dir(stage), path.Base(stage))
}

func (r Repository) runFileIO(ctx context.Context, script string, args ...string) (string, error) {
	result, err := r.workspace.Exec(ctx, sandbox.Command{
		Program: "sh",
		Args:    append([]string{"-c", script, "shinona-file-io"}, args...),
	})
	if err != nil {
		return "", err
	}
	switch {
	case result.ExitCode == 2:
		return "", ErrPath
	case result.ExitCode == 3 || result.Truncated:
		return "", ErrTooLarge
	case result.ExitCode != 0:
		return "", fmt.Errorf("workspace file operation failed (exit %d): %s", result.ExitCode, strings.TrimSpace(result.Stderr))
	default:
		return result.Stdout, nil
	}
}

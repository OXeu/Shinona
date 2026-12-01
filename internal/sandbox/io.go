package sandbox

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
)

const (
	MaxFileBytes       = 64 << 10
	DefaultOutputLimit = 16 << 10
)

// ErrFileTooLarge reports a file that exceeds MaxFileBytes.
var ErrFileTooLarge = errors.New("file exceeds 64 KiB")

// CheckFileSize checks the workspace file transfer limit.
func CheckFileSize(size int) error {
	if size > MaxFileBytes {
		return ErrFileTooLarge
	}
	return nil
}

// ReadBoundedFile reads a workspace file, using one extra byte to detect overflow.
func ReadBoundedFile(reader io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, MaxFileBytes+1))
	if sizeErr := CheckFileSize(len(data)); sizeErr != nil {
		return nil, sizeErr
	}
	return data, err
}

// ValidWorkspaceRelativePath reports whether name is a valid workspace-relative
// path for repository operations or directory selection. A dot denotes the root.
func ValidWorkspaceRelativePath(name string) bool {
	return len(name) <= 1024 && fs.ValidPath(name) && !strings.ContainsRune(name, 0) &&
		!slices.Contains(strings.Split(name, "/"), ".git")
}

func WorkspacePath(name string) (string, error) {
	clean := path.Clean(name)
	if clean == "." || clean == ".." || path.IsAbs(clean) || strings.HasPrefix(clean, "../") || strings.ContainsRune(clean, 0) {
		return "", errors.New("use a file path relative to the workspace")
	}
	return clean, nil
}

// Output consumes a full stream while retaining at most limit bytes.
type Output struct {
	data      bytes.Buffer
	remaining int
	truncated bool
}

func NewOutput(limit int) *Output { return &Output{remaining: max(limit, 0)} }

func (o *Output) Write(data []byte) (int, error) {
	n := min(o.remaining, len(data))
	o.remaining -= n
	o.truncated = o.truncated || n < len(data)
	_, _ = o.data.Write(data[:n])
	return len(data), nil
}

func (o *Output) String() string  { return o.data.String() }
func (o *Output) Truncated() bool { return o.truncated }

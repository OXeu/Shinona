package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/OXeu/shinona/internal/sandbox"
)

// Verify the opened descriptor as well as the path so renaming a parent or
// swapping in a symlink during the open cannot redirect the bytes we read.
const artifactWorkspaceScript = `set -eu
export LC_ALL=C
cd -P .
root=${PWD%/}
resolved=$(realpath -e -- "$root/$1" && printf .) || exit 42
target=${resolved%??}
case "$target" in "$root"/*) ;; *) exit 42 ;; esac
case "${target#"$root"}" in */.git|*/.git/*) exit 42 ;; esac
[ -f "$target" ] || exit 42
exec 3< "$target"
opened="/proc/$$/fd/3"
resolved=$(readlink "$opened" && printf .) || exit 42
[ "${resolved%??}" = "$target" ] && [ -f "$opened" ] || exit 42
fingerprint=$(stat -Lc '%s:%d:%i:%y:%z' "$opened") || exit 42
if [ "$2" = "" ]; then
  printf '%s' "$fingerprint"
  exit
fi
[ "$fingerprint" = "$2" ] || exit 42
dd if="$opened" bs="$3" skip="$4" count=1 status=none
[ "$(stat -Lc '%s:%d:%i:%y:%z' "$opened")" = "$fingerprint" ] || exit 42
`

// OpenWorkspaceArtifact checks for a regular workspace file and opens a
// bounded reader. Keep the workspace lease for the reader's entire lifetime.
func OpenWorkspaceArtifact(ctx context.Context, ws sandbox.Workspace, name string) (io.Reader, int64, error) {
	if !ValidArtifactPath(name) {
		return nil, 0, ErrArtifactInvalid
	}
	file := &workspaceArtifact{ctx: ctx, ws: ws, path: name}
	fingerprint, err := file.inspect("", 0)
	if err != nil {
		return nil, 0, err
	}
	sizeText, _, found := strings.Cut(fingerprint, ":")
	size, err := strconv.ParseInt(sizeText, 10, 64)
	if !found || err != nil || size < 0 {
		return nil, 0, fmt.Errorf("%w: invalid workspace file size", ErrArtifactInvalid)
	}
	file.fingerprint, file.remaining = fingerprint, size
	return file, size, nil
}

type workspaceArtifact struct {
	ctx         context.Context
	ws          sandbox.Workspace
	path        string
	fingerprint string
	remaining   int64
	block       int64
	buffer      string
}

func (f *workspaceArtifact) inspect(fingerprint string, outputLimit int) (string, error) {
	result, err := f.ws.Exec(f.ctx, sandbox.Command{
		Program: "sh", StdoutLimit: outputLimit,
		Args: []string{
			"-c", artifactWorkspaceScript, "shinona-artifact", f.path,
			fingerprint, strconv.Itoa(sandbox.MaxFileBytes), strconv.FormatInt(f.block, 10),
		},
	})
	switch {
	case err != nil:
		return "", err
	case result.ExitCode == 42:
		return "", ErrArtifactExpired
	case result.ExitCode != 0 || result.Truncated:
		return "", fmt.Errorf("%w: could not read the workspace file", ErrArtifactInvalid)
	default:
		return result.Stdout, nil
	}
}

func (f *workspaceArtifact) Read(p []byte) (int, error) {
	if f.buffer == "" && f.remaining == 0 {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	if f.buffer == "" {
		size := min(f.remaining, sandbox.MaxFileBytes)
		block, err := f.inspect(f.fingerprint, int(size))
		if err != nil {
			return 0, err
		}
		if int64(len(block)) != size {
			return 0, ErrArtifactExpired
		}
		f.buffer = block
		f.remaining -= size
		f.block++
	}
	n := copy(p, f.buffer)
	f.buffer = f.buffer[n:]
	return n, nil
}

// ReadArtifact supplies persisted bytes or an owner-scoped live reader.
func (s *Service) ReadArtifact(ctx context.Context, ownerID, id string, use func(Artifact, io.Reader) error) error {
	item, data, err := s.GetArtifact(ctx, ownerID, id)
	if err != nil {
		return err
	}
	if item.Persisted {
		return use(item, bytes.NewReader(data))
	}
	var used bool
	var readErr error
	err = s.InspectWorkspace(ctx, ownerID, item.SessionID, func(ctx context.Context, ws sandbox.Workspace) error {
		// Providers may retry inspection after a transport error. Once the
		// caller starts consuming bytes, it owns the response stream.
		if used {
			return readErr
		}
		reader, size, err := OpenWorkspaceArtifact(ctx, ws, item.Path)
		if err != nil {
			return err
		}
		if size != item.SizeBytes {
			return ErrArtifactExpired
		}
		used = true
		readErr = use(item, reader)
		return readErr
	})
	if errors.Is(err, ErrWorkspaceUnavailable) {
		return ErrArtifactExpired
	}
	return err
}

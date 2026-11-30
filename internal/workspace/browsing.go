package workspace

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/OXeu/shinona/internal/sandbox"
)

const requireWorkspacePath = `case "$target" in "$root"|"${root%/}"/*) ;; *) exit "$path_error" ;; esac; ` +
	`case "$target" in */.git|*/.git/*) exit "$path_error" ;; esac; `

// Directory operations only need the shell's physical directory resolution.
const resolveWorkspaceDirectory = `set -eu; cd -P . || exit "$path_error"; root=$PWD;
cd -P "./$1" || exit "$path_error"; target=$PWD; ` + requireWorkspacePath

const resolveDirectory = `path_error=2; ` + resolveWorkspaceDirectory

// Physical directory resolution cannot follow the final link to a file.
const resolveFile = resolveDirectory + `target=./$2; if [ -L "$target" ]; then ` +
	`target=$(realpath "$target" && printf .) || exit 2; target=${target%??}; ` + requireWorkspacePath + `fi; `

const readPreview = resolveFile + `[ -f "$target" ] && dd if="$target" bs="$3" count=1 2>/dev/null`

const previewBytes = sandbox.DefaultOutputLimit

func (r Repository) Directory(ctx context.Context, folder string) (Directory, error) {
	command, err := r.DirectoryCommand(folder)
	if err != nil {
		return Directory{}, err
	}
	result, err := r.workspace.Exec(ctx, command)
	if err != nil {
		return Directory{}, err
	}
	return r.ParseDirectory(folder, result)
}

func (r Repository) DirectoryCommand(folder string) (sandbox.Command, error) {
	if folder != "." && !validPath(folder) {
		return sandbox.Command{}, ErrPath
	}
	return sandbox.Command{Program: "sh", Args: []string{
		"-c", resolveDirectory + `for entry in ./* ./.[!.]* ./..?*; do
  if [ "$entry" = "./.git" ] || [ -L "$entry" ]; then continue; fi
  if [ -d "$entry" ]; then
    kind=d
  elif [ -f "$entry" ]; then
    kind=f
  else
    continue
  fi
  printf '%s\000%s\000' "$kind" "${entry#./}"
done`, "shinona-list", folder,
	}}, nil
}

func (r Repository) ParseDirectory(folder string, result sandbox.Result) (Directory, error) {
	if result.ExitCode != 0 {
		return Directory{}, ErrPath
	}
	list := Directory{Entries: []Entry{}, Truncated: result.Truncated}
	fields := terminatedFields(result.Stdout)
	for i := 0; i+1 < len(fields); i += 2 {
		name := fields[i+1]
		entry := path.Join(folder, name)
		if validPath(entry) {
			list.Entries = append(list.Entries, Entry{Path: entry, Name: name, Directory: fields[i] == "d"})
		}
	}
	slices.SortFunc(list.Entries, func(a, b Entry) int {
		if a.Directory != b.Directory {
			if a.Directory {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return list, nil
}

// ResolveRoot verifies that a workspace-relative directory exists, stays inside
// the workspace, and is not the Git metadata directory.
func (r Repository) ResolveRoot(ctx context.Context, root string) error {
	command, noop, err := r.ResolveRootCommand(root)
	if err != nil || noop {
		return err
	}
	result, err := r.workspace.Exec(ctx, command)
	if err != nil {
		return err
	}
	return r.ParseResolveRoot(result)
}

func (r Repository) ResolveRootCommand(root string) (sandbox.Command, bool, error) {
	if root == "" || root == "." {
		return sandbox.Command{}, true, nil
	}
	if !validPath(root) {
		return sandbox.Command{}, false, ErrPath
	}
	return sandbox.Command{Program: "sh", Args: []string{"-c", resolveDirectory, "shinona-root", root}}, false, nil
}

func (r Repository) ParseResolveRoot(result sandbox.Result) error {
	if result.ExitCode != 0 {
		return ErrPath
	}
	return nil
}

// File previews a workspace-relative file, so the files panel can browse the
// whole workspace and choose a directory.
func (r Repository) File(ctx context.Context, name string) (Preview, error) {
	command, err := r.FileCommand(name)
	if err != nil {
		return Preview{}, err
	}
	result, err := r.workspace.Exec(ctx, command)
	if err != nil {
		return Preview{}, err
	}
	return r.ParseFile(result)
}

func (r Repository) FileCommand(name string) (sandbox.Command, error) {
	if !validPath(name) {
		return sandbox.Command{}, ErrPath
	}
	// Read one byte past the preview boundary to distinguish an exact fit.
	return sandbox.Command{Program: "sh", StdoutLimit: previewBytes + 1, Args: []string{
		"-c", readPreview, "shinona-file", path.Dir(name), path.Base(name), strconv.Itoa(previewBytes + 1),
	}}, nil
}

func (r Repository) ParseFile(result sandbox.Result) (Preview, error) {
	return parsePreview(result)
}

func parsePreview(result sandbox.Result) (Preview, error) {
	if result.ExitCode != 0 {
		return Preview{}, ErrPath
	}
	if len(result.Stdout) > previewBytes {
		result.Stdout = result.Stdout[:previewBytes]
		result.Truncated = true
	}
	if strings.ContainsRune(result.Stdout, 0) {
		return Preview{}, ErrBinary
	}
	text := result.Stdout
	if !utf8.ValidString(text) {
		for offset := 0; offset < len(text); {
			if result.Truncated && !utf8.FullRuneInString(text[offset:]) {
				text = text[:offset]
				break
			}
			runeValue, size := utf8.DecodeRuneInString(text[offset:])
			if runeValue == utf8.RuneError && size == 1 {
				return Preview{}, fmt.Errorf("%w: invalid UTF-8", ErrBinary)
			}
			offset += size
		}
	}
	return Preview{Text: text, Truncated: result.Truncated}, nil
}

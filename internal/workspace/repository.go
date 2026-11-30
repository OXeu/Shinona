// Package workspace reads and commits repository content inside a sandbox lease.
package workspace

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"

	"github.com/OXeu/shinona/internal/sandbox"
)

var (
	ErrRepository = errors.New("the workspace root does not contain a Git repository")
	ErrPath       = errors.New("workspace path is invalid or unavailable")
	ErrBinary     = errors.New("binary files cannot be previewed")
	ErrCommit     = errors.New("the selected changes could not be committed")
)

type Change struct {
	Path      string `json:"path"`
	Status    string `json:"status"`
	Untracked bool   `json:"untracked"`
	Original  string `json:"-"`
}

type Changes struct {
	Branch    string   `json:"branch"`
	Entries   []Change `json:"entries"`
	Truncated bool     `json:"truncated"`
	Additions int      `json:"additions"`
	Deletions int      `json:"deletions"`
}

type Commit struct {
	Hash    string `json:"hash"`
	Short   string `json:"short"`
	Author  string `json:"author"`
	Date    string `json:"date"`
	Subject string `json:"subject"`
}

type History struct {
	Entries   []Commit `json:"entries"`
	Truncated bool     `json:"truncated"`
}

type Entry struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Directory bool   `json:"directory"`
}

type Directory struct {
	Entries   []Entry `json:"entries"`
	Truncated bool    `json:"truncated"`
}

type Preview struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

// Repository reads and commits content under a working directory. The root is
// a workspace-relative directory that scopes changes, history, and paths to the
// directory the user selected as their workspace.
type Repository struct {
	workspace sandbox.Workspace
	root      string
}

func New(ws sandbox.Workspace) Repository { return Repository{workspace: ws} }

// At scopes the repository to a workspace-relative directory. An empty root
// keeps the workspace root.
func (r Repository) At(root string) Repository {
	r.root = root
	return r
}

// workTree reports the scoped directory relative to the top of its Git work
// tree. The prefix is empty when the selected directory is the work tree top,
// which happens when a project keeps its repository in a workspace subfolder.
// ErrRepository reports a directory outside every work tree.
func (r Repository) workTree(ctx context.Context) (string, error) {
	result, err := r.git(ctx, "rev-parse", "--is-inside-work-tree", "--show-prefix")
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 {
		return "", ErrRepository
	}
	inside, prefix, _ := strings.Cut(result.Stdout, "\n")
	if inside != "true" {
		return "", ErrRepository
	}
	return strings.TrimSuffix(prefix, "\n"), nil
}

// relative converts a work-tree path to the scoped directory. The second result
// is false when the path falls outside the scope.
func relative(prefix, name string) (string, bool) {
	if prefix == "" {
		return name, true
	}
	return strings.CutPrefix(name, prefix)
}

func (r Repository) git(ctx context.Context, args ...string) (sandbox.Result, error) {
	return r.workspace.Exec(ctx, r.gitCommand(0, args...))
}

const gitOptions = "--literal-pathspecs -c core.hooksPath=/dev/null -c core.fsmonitor=false " +
	"-c commit.gpgSign=false -c color.ui=false"

func (r Repository) gitCommand(limit int, args ...string) sandbox.Command {
	args = append(strings.Fields(gitOptions), args...)
	command := sandbox.Command{Program: "git", Args: args, StdoutLimit: limit}
	if r.root != "" {
		command.Program = "sh"
		command.Args = append([]string{"-c", resolveDirectory + `shift; exec git "$@"`, "shinona-git", r.root}, args...)
	}
	return command
}

const gitStatus = "--no-optional-locks status --porcelain=v1 -z --untracked-files=all --"

func (r Repository) statusCommand(limit int, paths ...string) sandbox.Command {
	// The scope-wide pathspec reports cross-boundary renames as additions
	// or deletions on this side.
	return r.gitCommand(limit, append(strings.Fields(gitStatus), paths...)...)
}

func (r Repository) status(ctx context.Context, limit int, paths ...string) (sandbox.Result, error) {
	result, err := r.workspace.Exec(ctx, r.statusCommand(limit, paths...))
	if err == nil && result.ExitCode != 0 {
		err = ErrRepository
	}
	return result, err
}

func statusEntries(output, prefix string) []Change {
	return parseStatusEntries(terminatedFields(output), prefix)
}

func parseStatusEntries(fields []string, prefix string) []Change {
	entries := []Change{}
	for i := 0; i < len(fields); i++ {
		field := fields[i]
		if len(field) < 4 {
			continue
		}
		entry := Change{Path: field[3:], Status: strings.TrimSpace(field[:2]), Untracked: field[:2] == "??"}
		if strings.ContainsAny(entry.Status, "RC") {
			i++
			if i >= len(fields) {
				break
			}
			if strings.Contains(entry.Status, "R") {
				entry.Original = fields[i]
			}
		}
		// Status reports paths from the repository root. Convert them to the
		// scoped directory and drop anything the pathspec let through anyway.
		var ok bool
		if entry.Path, ok = relative(prefix, entry.Path); !ok {
			continue
		}
		if entry.Original != "" {
			if entry.Original, ok = relative(prefix, entry.Original); !ok {
				entry.Original = ""
			}
		}
		if validPath(entry.Path) {
			entries = append(entries, entry)
		}
	}
	return entries
}

func validPath(name string) bool {
	return name != "." && len(name) <= 1024 && fs.ValidPath(name) && !strings.ContainsRune(name, 0) &&
		!slices.Contains(strings.Split(name, "/"), ".git")
}

func terminatedFields(text string) []string {
	fields := strings.Split(text, "\x00")
	return fields[:len(fields)-1]
}

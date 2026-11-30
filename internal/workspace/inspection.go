package workspace

import (
	"context"
	"path"
	"strconv"
	"strings"

	"github.com/OXeu/shinona/internal/sandbox"
)

const gitInspection = `path_error=10; ` + resolveWorkspaceDirectory + `
git_run() { git ` + gitOptions + ` "$@"; }
newline='
'
work_tree=$(git_run rev-parse --is-inside-work-tree --show-prefix && printf .) || exit 10
case "$work_tree" in "true$newline"*) ;; *) exit 10 ;; esac
shift
`

func (r Repository) gitInspectionCommand(limit int, name, script string, args ...string) sandbox.Command {
	return sandbox.Command{
		Program: "sh", Args: append([]string{"-c", gitInspection + script, name, r.root}, args...), StdoutLimit: limit,
	}
}

func (r Repository) History(ctx context.Context) (History, error) {
	result, err := r.workspace.Exec(ctx, r.HistoryCommand())
	if err != nil {
		return History{}, err
	}
	return r.ParseHistory(result)
}

const historyScript = `
git_run rev-parse --quiet --verify HEAD >/dev/null || exit 0
git_run log -z -n 40 --format=%H%x00%h%x00%an%x00%aI%x00%s -- .
`

func (r Repository) HistoryCommand() sandbox.Command {
	return r.gitInspectionCommand(0, "shinona-history", historyScript)
}

func (r Repository) ParseHistory(result sandbox.Result) (History, error) {
	if result.ExitCode != 0 {
		return History{}, ErrRepository
	}
	history := History{Entries: []Commit{}, Truncated: result.Truncated}
	fields := terminatedFields(result.Stdout)
	for i := 0; i+4 < len(fields); i += 5 {
		history.Entries = append(history.Entries, Commit{
			Hash: fields[i], Short: fields[i+1], Author: fields[i+2], Date: fields[i+3], Subject: fields[i+4],
		})
	}
	return history, nil
}

func (r Repository) Diff(ctx context.Context, name, revision string) (Preview, error) {
	command, err := r.DiffCommand(name, revision)
	if err != nil {
		return Preview{}, err
	}
	result, err := r.workspace.Exec(ctx, command)
	if err != nil {
		return Preview{}, err
	}
	return r.ParseDiff(result)
}

// With --exit-code, Git signals a nonempty diff with status 1. This lets the
// patch stream to stdout while the shell still decides whether to read the file.
const diffScript = `
git_diff() { git_run diff --no-ext-diff --no-textconv --exit-code "$@"; }
name=$1
shift
if git_diff HEAD -- "$name"; then
	:
elif [ "$?" -eq 1 ]; then
	exit 0
elif git_diff --cached -- "$name"; then
	:
elif [ "$?" -eq 1 ]; then
	exit 0
else
	exit 2
fi
cd -P "$root" || exit 2
` + readPreview

func (r Repository) DiffCommand(name, revision string) (sandbox.Command, error) {
	if revision != "" {
		if !objectID(revision) {
			return sandbox.Command{}, ErrPath
		}
		const show = `git_run show --format= --no-ext-diff --no-textconv "$1" -- . || exit 2`
		return r.gitInspectionCommand(0, "shinona-show", show, revision), nil
	}
	if !validPath(name) {
		return sandbox.Command{}, ErrPath
	}
	fullName := path.Join(r.root, name)
	return r.gitInspectionCommand(previewBytes+1, "shinona-diff", diffScript,
		name, path.Dir(fullName), path.Base(fullName), strconv.Itoa(previewBytes+1)), nil
}

func (r Repository) ParseDiff(result sandbox.Result) (Preview, error) {
	if result.ExitCode == 10 {
		return Preview{}, ErrRepository
	}
	return parsePreview(result)
}

func objectID(value string) bool {
	return (len(value) == 40 || len(value) == 64) && strings.Trim(value, "0123456789abcdef") == ""
}

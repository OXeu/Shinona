package workspace

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

func (r Repository) Commit(ctx context.Context, email, message string, selected []string) (_ string, err error) {
	message = strings.TrimSpace(message)
	if message == "" || len(message) > 4096 || strings.ContainsRune(message, 0) || len(selected) == 0 {
		return "", ErrCommit
	}
	entries, err := r.selectedChanges(ctx, selected)
	if err != nil {
		return "", err
	}
	var untracked, paths []string
	for _, entry := range entries {
		if entry.Untracked {
			untracked = append(untracked, entry.Path)
		}
		paths = append(paths, entry.Path)
		if entry.Original != "" {
			paths = append(paths, entry.Original)
		}
	}
	if len(untracked) > 0 {
		defer func() {
			if err == nil {
				return
			}
			cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer stop()
			reset, resetErr := r.git(cleanup, append([]string{"reset", "--"}, untracked...)...)
			err = errors.Join(err, commitError("roll back intent to add", reset, resetErr))
		}()
		staged, stageErr := r.git(ctx, append([]string{"add", "-N", "--"}, untracked...)...)
		if err := commitError("mark untracked files for addition", staged, stageErr); err != nil {
			return "", err
		}
	}
	name, _, _ := strings.Cut(email, "@")
	args := []string{"-c", "user.name=" + name, "-c", "user.email=" + email,
		"commit", "--only", "--message", message, "--"}
	committed, err := r.git(ctx, append(args, paths...)...)
	if err := commitError("commit selected changes", committed, err); err != nil {
		return "", err
	}
	head, err := r.git(ctx, "rev-parse", "--short", "HEAD")
	if err != nil || head.ExitCode != 0 {
		return "", nil
	}
	return strings.TrimSpace(head.Stdout), nil
}

func (r Repository) selectedChanges(ctx context.Context, selected []string) ([]Change, error) {
	pending := make(map[string]bool, len(selected))
	for _, name := range selected {
		if !validPath(name) || pending[name] {
			return nil, ErrCommit
		}
		pending[name] = true
	}
	prefix, err := r.workTree(ctx)
	if err != nil {
		return nil, err
	}
	changes, truncated, err := r.changesForSelection(ctx, prefix, selected, pending)
	if err != nil {
		return nil, err
	}
	byPath := make(map[string]Change, len(selected))
	for _, entry := range changes {
		if pending[entry.Path] {
			byPath[entry.Path] = entry
		}
	}
	entries := make([]Change, 0, len(selected))
	for _, name := range selected {
		entry, ok := byPath[name]
		if !ok && truncated {
			entry, err = r.checkTruncatedStatus(ctx, prefix, name)
			if err != nil {
				return nil, err
			}
			ok = true
		}
		if !ok {
			return nil, ErrCommit
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func (r Repository) changesForSelection(
	ctx context.Context, prefix string, selected []string, pending map[string]bool,
) ([]Change, bool, error) {
	status, err := r.status(ctx, sandbox.MaxFileBytes, selected...)
	if err != nil {
		return nil, false, err
	}
	changes := statusEntries(status.Stdout, prefix)
	// Narrow pathspecs can change how Git pairs renames. Consult the whole
	// scope when a tracked path could be on either side of a move.
	if !status.Truncated && !slices.ContainsFunc(changes, func(entry Change) bool {
		return pending[entry.Path] && strings.ContainsAny(entry.Status, "ADRC")
	}) {
		return changes, false, nil
	}
	status, err = r.status(ctx, sandbox.MaxFileBytes, ".")
	if err != nil {
		return nil, false, err
	}
	return statusEntries(status.Stdout, prefix), status.Truncated, nil
}

const selectStatusEntry = statusRecordsScript + `
target=$1
shift
records=$(status_records 0 "$target" "$@") || exit 2
while IFS= read -r record; do
	[ -n "$record" ] || break
	printf '%b\000' "$record"
done <<EOF
$records
EOF
`

func (r Repository) checkTruncatedStatus(ctx context.Context, prefix, name string) (Change, error) {
	command := r.statusCommand(0, ".")
	args := []string{"-c", selectStatusEntry, "shinona-status", statusPathKey(prefix + name), command.Program}
	status, err := r.workspace.Exec(ctx, sandbox.Command{
		Program: "sh", Args: append(args, command.Args...), StdoutLimit: sandbox.MaxFileBytes,
	})
	if err != nil {
		return Change{}, err
	}
	if status.ExitCode != 0 {
		if detail := strings.TrimSpace(status.Stderr); detail != "" {
			return Change{}, fmt.Errorf("%w: %s", ErrRepository, detail)
		}
		return Change{}, ErrRepository
	}
	for _, entry := range statusEntries(status.Stdout, prefix) {
		if entry.Path == name {
			return entry, nil
		}
	}
	return Change{}, ErrCommit
}

func commitError(operation string, result sandbox.Result, err error) error {
	if detail := strings.TrimSpace(result.Stderr); detail != "" && (err != nil || result.ExitCode != 0) {
		err = errors.Join(err, errors.New(detail))
	}
	if err != nil {
		return errors.Join(ErrCommit, fmt.Errorf("%s (exit %d): %w", operation, result.ExitCode, err))
	}
	if result.ExitCode != 0 {
		return errors.Join(ErrCommit, fmt.Errorf("%s (exit %d)", operation, result.ExitCode))
	}
	return nil
}

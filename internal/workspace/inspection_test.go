package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

type countingWorkspace struct {
	sandbox.Workspace
	calls int
}

func (w *countingWorkspace) Exec(ctx context.Context, command sandbox.Command) (sandbox.Result, error) {
	w.calls++
	return w.Workspace.Exec(ctx, command)
}

func TestChangesUsesOneExecForScopedStatusAndCounts(t *testing.T) {
	dir := scaffold(t)
	const branch = "inspect\u00a0"
	gitTest(t, dir, "checkout", "-qb", branch)
	write(t, dir, "api/edit.txt", "a\nb\n")
	write(t, dir, "api/old\n", "rename me\n")
	gitTest(t, dir, "add", "api")
	gitTest(t, dir, "commit", "-qm", "prepare")
	gitTest(t, dir, "mv", "api/main.go", "web/main.go")
	gitTest(t, dir, "mv", "api/old\n", "api/z\tnew\n")
	write(t, dir, "api/edit.txt", "a\nB\nextra\n")
	const untracked = "- loose\t\\name\n"
	write(t, dir, "api/"+untracked, "first\nsecond")
	write(t, dir, "api/binary", "\x00\n")
	write(t, dir, "api/bad-\xff", "invalid UTF-8 path\n")
	write(t, dir, "web/outside", "outside\n")

	ws := &countingWorkspace{Workspace: localWorkspace{dir}}
	changes, err := New(ws).At("api").Changes(t.Context())
	want := []Change{
		{Path: "edit.txt", Status: "M"},
		{Path: "main.go", Status: "D"},
		{Path: "z\tnew\n", Status: "R", Original: "old\n"},
		{Path: untracked, Status: "??", Untracked: true},
		{Path: "binary", Status: "??", Untracked: true},
	}
	if err != nil || ws.calls != 1 || changes.Branch != branch || changes.Truncated ||
		changes.Additions != 5 || changes.Deletions != 3 || !slices.Equal(changes.Entries, want) {
		t.Fatalf("Changes = %+v, %v, with %d Exec calls", changes, err, ws.calls)
	}
}

func TestChangesUsesOneExecWithoutHEAD(t *testing.T) {
	dir := t.TempDir()
	gitTest(t, dir, "init", "-qb", "initial")
	write(t, dir, "staged.txt", "one\n")
	gitTest(t, dir, "add", "staged.txt")
	write(t, dir, "staged.txt", "one\ntwo\n")
	write(t, dir, "untracked.txt", "three\n")
	ws := &countingWorkspace{Workspace: localWorkspace{dir}}
	changes, err := New(ws).Changes(t.Context())
	want := []Change{{Path: "staged.txt", Status: "AM"}, {Path: "untracked.txt", Status: "??", Untracked: true}}
	if err != nil || ws.calls != 1 || changes.Branch != "initial" || changes.Truncated ||
		changes.Additions != 3 || changes.Deletions != 0 || !slices.Equal(changes.Entries, want) {
		t.Fatalf("Changes = %+v, %v, with %d Exec calls", changes, err, ws.calls)
	}
}

func TestChangesPreservesStatusTruncation(t *testing.T) {
	dir := t.TempDir()
	gitTest(t, dir, "init", "-qb", "initial")
	const files = 90
	for i := range files {
		write(t, dir, fmt.Sprintf("%03d-%s\n", i, strings.Repeat("x", 200)), "one\n")
	}
	ws := &countingWorkspace{Workspace: localWorkspace{dir}}
	changes, err := New(ws).Changes(t.Context())
	if err != nil || ws.calls != 1 || changes.Branch != "initial" || !changes.Truncated ||
		len(changes.Entries) == 0 || len(changes.Entries) >= files || changes.Additions != len(changes.Entries) {
		t.Fatalf("Changes = %d entries, +%d, truncated=%t, %v, with %d Exec calls",
			len(changes.Entries), changes.Additions, changes.Truncated, err, ws.calls)
	}
	for _, entry := range changes.Entries {
		if !strings.HasSuffix(entry.Path, "\n") {
			t.Fatalf("incomplete status record: %+v", entry)
		}
	}
}

func TestChangesHandlesGitStatusFailureAndDisappearingFiles(t *testing.T) {
	dir := t.TempDir()
	gitTest(t, dir, "init", "-qb", "initial")
	write(t, dir, "vanish", "gone\n")
	write(t, dir, "kept", "one\ntwo\n")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	const wrapper = `#!/bin/sh
for arg do
	case "$arg:$SHINONA_TEST_GIT_MODE" in
	status:fail) printf '?? vanish\000'; exit 2 ;;
	--no-index:vanish) rm -f ./vanish ;;
	esac
done
exec "$SHINONA_TEST_GIT" "$@"
`
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHINONA_TEST_GIT", git)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Run("status failure after partial output", func(t *testing.T) {
		t.Setenv("SHINONA_TEST_GIT_MODE", "fail")
		ws := &countingWorkspace{Workspace: localWorkspace{dir}}
		if _, err := New(ws).Changes(t.Context()); !errors.Is(err, ErrRepository) || ws.calls != 1 {
			t.Fatalf("Changes returned %v with %d calls", err, ws.calls)
		}
	})
	t.Run("untracked file removed after status", func(t *testing.T) {
		t.Setenv("SHINONA_TEST_GIT_MODE", "vanish")
		ws := &countingWorkspace{Workspace: localWorkspace{dir}}
		changes, err := New(ws).Changes(t.Context())
		want := []Change{{Path: "kept", Status: "??", Untracked: true}, {Path: "vanish", Status: "??", Untracked: true}}
		if err != nil || ws.calls != 1 || changes.Additions != 2 || changes.Deletions != 0 || !slices.Equal(changes.Entries, want) {
			t.Fatalf("Changes = %+v, %v, with %d Exec calls", changes, err, ws.calls)
		}
	})
}

func TestHistoryUsesOneExecWithOrWithoutHEAD(t *testing.T) {
	t.Run("commits", func(t *testing.T) {
		ws := &countingWorkspace{Workspace: localWorkspace{scaffold(t)}}
		history, err := New(ws).At("api").History(t.Context())
		if err != nil || ws.calls != 1 || history.Truncated || len(history.Entries) != 2 {
			t.Fatalf("History = %+v, %v, with %d Exec calls", history, err, ws.calls)
		}
		first, second := history.Entries[0], history.Entries[1]
		if !objectID(first.Hash) || first.Short == "" || first.Author != "A" || first.Date == "" ||
			first.Subject != "touch-api" || second.Subject != "base" {
			t.Fatalf("unexpected commits: %+v", history.Entries)
		}
	})
	t.Run("unborn", func(t *testing.T) {
		dir := t.TempDir()
		gitTest(t, dir, "init", "-q")
		ws := &countingWorkspace{Workspace: localWorkspace{dir}}
		history, err := New(ws).History(t.Context())
		if err != nil || ws.calls != 1 || history.Truncated || history.Entries == nil || len(history.Entries) != 0 {
			t.Fatalf("History = %+v, %v, with %d Exec calls", history, err, ws.calls)
		}
	})
}

func TestGitInspectionOutsideRepositoryUsesOneExec(t *testing.T) {
	ws := &countingWorkspace{Workspace: localWorkspace{t.TempDir()}}
	repo := New(ws)
	_, changesErr := repo.Changes(t.Context())
	if !errors.Is(changesErr, ErrRepository) || ws.calls != 1 {
		t.Fatalf("Changes returned %v with %d calls", changesErr, ws.calls)
	}
	_, historyErr := repo.History(t.Context())
	if !errors.Is(historyErr, ErrRepository) || ws.calls != 2 {
		t.Fatalf("History returned %v with %d total calls", historyErr, ws.calls)
	}
	_, diffErr := repo.Diff(t.Context(), "file", "")
	if !errors.Is(diffErr, ErrRepository) || ws.calls != 3 {
		t.Fatalf("Diff returned %v with %d total calls", diffErr, ws.calls)
	}
}

func TestDiffUsesOneExec(t *testing.T) {
	dir := scaffold(t)
	repo := New(localWorkspace{dir}).At("api")
	history, err := repo.History(t.Context())
	if err != nil || len(history.Entries) == 0 {
		t.Fatalf("get commit for diff: %+v, %v", history, err)
	}
	write(t, dir, "api/main.go", "updated\n")
	write(t, dir, "api/fresh\n.txt", "fresh\n\n")
	write(t, dir, "api/binary", "prefix\x00suffix")
	long := strings.Repeat("x", sandbox.DefaultOutputLimit-1)
	write(t, dir, "api/long", long+"é\n")
	unborn := t.TempDir()
	gitTest(t, unborn, "init", "-q")
	write(t, unborn, "staged.txt", "staged\n")
	gitTest(t, unborn, "add", "staged.txt")
	for _, tt := range []struct {
		label, dir, root, name, revision string
		want                             string
		isPatch, truncated               bool
		err                              error
	}{
		{label: "tracked", dir: dir, root: "api", name: "main.go", want: "+updated\n", isPatch: true},
		{label: "staged before HEAD", dir: unborn, name: "staged.txt", want: "+staged\n", isPatch: true},
		{label: "untracked", dir: dir, root: "api", name: "fresh\n.txt", want: "fresh\n\n"},
		{label: "revision", dir: dir, root: "api", revision: history.Entries[0].Hash, want: "main // changed\n", isPatch: true},
		{label: "binary", dir: dir, root: "api", name: "binary", err: ErrBinary},
		{label: "truncated fallback", dir: dir, root: "api", name: "long", want: long, truncated: true},
	} {
		t.Run(tt.label, func(t *testing.T) {
			ws := &countingWorkspace{Workspace: localWorkspace{tt.dir}}
			diff, err := New(ws).At(tt.root).Diff(t.Context(), tt.name, tt.revision)
			if ws.calls != 1 || !errors.Is(err, tt.err) || diff.Truncated != tt.truncated {
				t.Fatalf("Diff returned %d bytes, truncated=%t, %v, with %d calls", len(diff.Text), diff.Truncated, err, ws.calls)
			}
			if tt.isPatch {
				if !strings.HasPrefix(diff.Text, "diff --git ") || !strings.Contains(diff.Text, tt.want) {
					t.Fatalf("unexpected patch: %q", diff.Text)
				}
			} else if diff.Text != tt.want {
				t.Fatalf("preview = %d bytes, want %d", len(diff.Text), len(tt.want))
			}
		})
	}
	write(t, dir, "api/main.go", strings.Repeat("line\n", sandbox.DefaultOutputLimit))
	ws := &countingWorkspace{Workspace: localWorkspace{dir}}
	patch, err := New(ws).At("api").Diff(t.Context(), "main.go", "")
	if err != nil || ws.calls != 1 || !patch.Truncated || len(patch.Text) != sandbox.DefaultOutputLimit {
		t.Fatalf("long patch = %d bytes, truncated=%t, %v, with %d calls", len(patch.Text), patch.Truncated, err, ws.calls)
	}
}

type localDurableWorkspace struct {
	localWorkspace
	jobs string
}

func (w localDurableWorkspace) Exec(ctx context.Context, command sandbox.Command) (sandbox.Result, error) {
	if command.Program == "sh" && len(command.Args) >= 4 && strings.HasPrefix(command.Args[2], "durable-") {
		command.Args = slices.Clone(command.Args)
		command.Args[3] = filepath.Join(w.jobs, filepath.Base(command.Args[3]))
	}
	return w.localWorkspace.Exec(ctx, command)
}

func TestChangesCommandRunsAsDurableJob(t *testing.T) {
	dir := scaffold(t)
	write(t, dir, "api/extra\n.go", "package extra\n")
	ws := localDurableWorkspace{localWorkspace: localWorkspace{dir}, jobs: t.TempDir()}
	repo := New(ws).At("api")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	command := repo.ChangesCommand()
	missing, err := sandbox.ProbeDurableCommand(ctx, ws, "missing", command.StdoutLimit)
	if err == nil || missing != (sandbox.DurableSnapshot{State: sandbox.DurableLost}) {
		t.Fatalf("missing job = %+v, %v", missing, err)
	}
	start, err := sandbox.StartDurableCommand(ctx, ws, "changes", command)
	if err != nil || (start.State != sandbox.DurableRunning && start.State != sandbox.DurableDone) {
		t.Fatalf("start = %+v, %v", start, err)
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		snapshot, err := sandbox.ProbeDurableCommand(ctx, ws, "changes", command.StdoutLimit)
		if err != nil {
			t.Fatalf("probe = %+v, %v", snapshot, err)
		}
		if snapshot.State == sandbox.DurableDone {
			changes, err := repo.ParseChanges(snapshot.Result)
			want := []Change{{Path: "extra\n.go", Status: "??", Untracked: true}}
			if err != nil || !slices.Equal(changes.Entries, want) || changes.Additions != 1 || changes.Truncated {
				t.Fatalf("durable Changes = %+v, %v", changes, err)
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
}

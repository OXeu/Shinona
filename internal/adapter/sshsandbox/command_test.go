package sshsandbox

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

func TestContainerStartupUsesIntegerSleepDurations(t *testing.T) {
	dir := t.TempDir()
	const sleep = `#!/bin/sh
case "$1" in ''|*[!0-9]*) exit 2 ;; esac
printf '%s\n' "$1"
[ ! -f slept ] || exit 3
: > slept
`
	if err := os.WriteFile(filepath.Join(dir, "sleep"), []byte(sleep), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	args := DefaultContainerConfig().createArgs("fixture", "strict-image")
	command := exec.CommandContext(t.Context(), "sh", args[len(args)-2:]...)
	command.Dir = dir
	output, err := command.CombinedOutput()
	if err == nil || len(strings.Fields(string(output))) != 2 {
		t.Fatalf("expected the idle command to wait again and exit if sleep fails: %q, %v", output, err)
	}
}

func TestDockerCommandRoundTripsArgumentsAndInputThroughLoginShell(t *testing.T) {
	dir := t.TempDir()
	const stub = "#!/bin/sh\nprintf '%s\\000' \"$@\"\ncat\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_DATA_HOME", dir)
	const input = "stdin stays available to Docker\n"
	for _, shell := range [][]string{{"sh"}, {"dash"}, {"zsh", "-f"}, {"fish", "--no-config"}, {"tcsh", "-f"}} {
		t.Run(shell[0], func(t *testing.T) {
			path, err := exec.LookPath(shell[0])
			if err != nil {
				t.Skipf("%s is unavailable", shell[0])
			}
			for _, args := range [][]string{
				{"ps", "--format", "{{.ID}} {{.State}}"},
				{"exec", "-i", "fixture", "sh", "-c", startCommand, "sh", "sh", "-c", runCommand, "sh", "git", "status"},
				{"exec", "--", "", "+literal", `nested\path\`, "quotes ' and \"", "bang!", "line with final newlines\n\n", `$(exit 99)`, "中文"},
			} {
				command, err := dockerCommand(args)
				if err != nil {
					t.Fatal(err)
				}
				if args[1] == "-i" && !strings.HasPrefix(command, "exec docker ") {
					t.Fatal("ordinary workspace execution used the bootstrap")
				}
				options := append(slices.Clone(shell[1:]), "-c", command)
				runner := exec.CommandContext(t.Context(), path, options...)
				runner.Stdin = strings.NewReader(input)
				output, err := runner.CombinedOutput()
				if err != nil {
					t.Fatalf("Docker command failed: %q, %v", output, err)
				}
				pieces := bytes.Split(output, []byte{0})
				if len(pieces) != len(args)+1 || string(pieces[len(pieces)-1]) != input {
					t.Fatalf("invalid argument count or stdin: %q", output)
				}
				var got []string
				for _, piece := range pieces[:len(pieces)-1] {
					got = append(got, string(piece))
				}
				if !slices.Equal(got, args) {
					t.Fatalf("Docker received %q, want %q", got, args)
				}
			}
		})
	}
	if _, err := dockerCommand([]string{"bad\x00arg"}); err == nil {
		t.Fatal("accepted a null byte in a Docker argument")
	}
}

type localShellWorkspace struct {
	sandbox.Workspace
	directory string
	path      string
}

func (w localShellWorkspace) Exec(ctx context.Context, command sandbox.Command) (sandbox.Result, error) {
	const remoteRoot = "/tmp/.shinona-jobs/"
	if command.Program != "sh" || len(command.Args) < 4 || !strings.HasPrefix(command.Args[3], remoteRoot) {
		return sandbox.Result{}, errors.New("expected a durable sandbox control command")
	}
	args := slices.Clone(command.Args)
	job := strings.TrimPrefix(args[3], remoteRoot)
	if len(job) != 32 || filepath.Base(job) != job {
		return sandbox.Result{}, errors.New("invalid durable job ID")
	}
	// Map only the sandbox path argument into the fixture's temporary directory.
	args[3] = filepath.Join(w.directory, ".shinona-jobs", job)
	cmd := exec.CommandContext(ctx, "/bin/sh", args...)
	cmd.Dir = w.directory
	if w.path != "" {
		cmd.Env = append(cmd.Environ(), "PATH="+w.path)
	}
	stdout := sandbox.NewOutput(command.OutputLimit())
	stderr := sandbox.NewOutput(sandbox.DefaultOutputLimit)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run()
	result := sandbox.Result{Stdout: stdout.String(), Stderr: stderr.String(), Truncated: stdout.Truncated() || stderr.Truncated()}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		result.ExitCode, err = exit.ExitCode(), nil
	}
	return result, err
}

func TestDurableCommandReattachesWithoutRepeatingSideEffect(t *testing.T) {
	ws := localShellWorkspace{directory: t.TempDir()}
	const run = `
echo run >> counter.txt
echo hello
echo warn >&2
attempt=0
while [ ! -f continue ]; do
	[ "$attempt" -lt 100 ] || exit 1
	sleep 0.05
	attempt=$((attempt + 1))
done
`
	base, done := context.WithTimeout(t.Context(), 5*time.Second)
	defer done()
	ctx, cancel := context.WithCancel(base)
	defer cancel()
	command := sandbox.Command{Program: "sh", Args: []string{"-c", run}}
	opts := sandbox.DurableExecOptions{
		OnUpdate: func(stdout, stderr string) {
			if stdout == "hello\n" && stderr == "warn\n" {
				cancel()
			}
		},
		KillOnCancel: func(context.Context) bool { return false },
	}
	partial, err := sandbox.RunDurableCommand(ctx, ws, "reattach", command, opts)
	if !errors.Is(err, sandbox.ErrDurableDetached) || partial.Stdout != "hello\n" || partial.Stderr != "warn\n" {
		t.Fatalf("detach result = %+v, err = %v", partial, err)
	}
	if err := os.WriteFile(filepath.Join(ws.directory, "continue"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	result, err := sandbox.RunDurableCommand(base, ws, "reattach", command, sandbox.DurableExecOptions{})
	if err != nil || result != (sandbox.Result{Stdout: "hello\n", Stderr: "warn\n"}) {
		t.Fatalf("reattach result = %+v, err = %v", result, err)
	}
	data, err := os.ReadFile(filepath.Join(ws.directory, "counter.txt"))
	if err != nil || string(data) != "run\n" {
		t.Fatalf("side effects = %q, err = %v", data, err)
	}
}

func TestDurableCommandTimeoutKillsProcessGroup(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("setsid is unavailable")
	}
	ws := localShellWorkspace{directory: t.TempDir()}
	const run = `
trap '' TERM
sleep 30 &
sleeper=$!
printf '%s\n' "$sleeper" > sleeper.pid
echo before-timeout
echo warning >&2
wait "$sleeper"
`
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	command := sandbox.Command{Program: "sh", Args: []string{"-c", run}}
	opts := sandbox.DurableExecOptions{KillOnCancel: func(context.Context) bool { return true }}
	result, err := sandbox.RunDurableCommand(ctx, ws, "timeout", command, opts)
	if !errors.Is(err, context.DeadlineExceeded) || result.Stdout != "before-timeout\n" || result.Stderr != "warning\n" {
		t.Fatalf("timeout result = %+v, err = %v", result, err)
	}
	pid, err := os.ReadFile(filepath.Join(ws.directory, "sleeper.pid"))
	if err != nil {
		t.Fatal(err)
	}
	requireDurableProcessStopped(t, strings.TrimSpace(string(pid)))
}

func TestDurableCommandStopsWithoutSetsid(t *testing.T) {
	for _, fallback := range []string{"nohup", "sh"} {
		t.Run(fallback, func(t *testing.T) {
			path := t.TempDir()
			tools := []string{"sh", "mkdir", "mv", "rm", "sleep", "dd", "wc", "find"}
			if fallback == "nohup" {
				tools = append(tools, "nohup")
			}
			for _, tool := range tools {
				binary, err := exec.LookPath(tool)
				if err != nil {
					t.Skipf("%s is unavailable", tool)
				}
				if err := os.Symlink(binary, filepath.Join(path, tool)); err != nil {
					t.Fatal(err)
				}
			}
			ws := localShellWorkspace{directory: t.TempDir(), path: path}
			base, done := context.WithTimeout(t.Context(), 5*time.Second)
			defer done()
			ctx, cancel := context.WithCancel(base)
			defer cancel()
			command := sandbox.Command{Program: "sh", Args: []string{"-c", `printf '%s\n' "$$"; exec sleep 30`}}
			opts := sandbox.DurableExecOptions{OnUpdate: func(_, _ string) { cancel() }}
			result, err := sandbox.RunDurableCommand(ctx, ws, "fallback", command, opts)
			pid := strings.TrimSpace(result.Stdout)
			if _, pidErr := strconv.Atoi(pid); !errors.Is(err, context.Canceled) || pidErr != nil {
				t.Fatalf("fallback result = %+v, err = %v", result, err)
			}
			requireDurableProcessStopped(t, pid)
		})
	}
}

func requireDurableProcessStopped(t *testing.T, pid string) {
	t.Helper()
	for range 40 {
		output, err := exec.CommandContext(t.Context(), "ps", "-o", "stat=", "-p", pid).Output()
		if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 && len(output) == 0 {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if state := strings.TrimSpace(string(output)); strings.HasPrefix(state, "Z") || strings.HasPrefix(state, "X") {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("sandbox process %s survived cancellation", pid)
}

func TestDurableCommandTruncatesBinaryOutput(t *testing.T) {
	ws := localShellWorkspace{directory: t.TempDir()}
	command := sandbox.Command{
		Program: "dd", Args: []string{"if=/dev/zero", "bs=" + strconv.Itoa(sandbox.DefaultOutputLimit+1), "count=1"},
	}
	result, err := sandbox.RunDurableCommand(t.Context(), ws, "truncated", command, sandbox.DurableExecOptions{})
	if err != nil || result.ExitCode != 0 || !result.Truncated || result.Stdout != strings.Repeat("\x00", sandbox.DefaultOutputLimit) {
		t.Fatalf("exit=%d stdout=%d bytes truncated=%v err=%v", result.ExitCode, len(result.Stdout), result.Truncated, err)
	}
}

func TestDurableCommandPrunesOnlyFinishedOldJobs(t *testing.T) {
	ws := localShellWorkspace{directory: t.TempDir()}
	root := filepath.Join(ws.directory, ".shinona-jobs")
	finished, unfinished := filepath.Join(root, strings.Repeat("a", 32)), filepath.Join(root, strings.Repeat("b", 32))
	old := time.Now().Add(-2 * time.Hour)
	for _, dir := range []string{finished, unfinished} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatal(err)
		}
	}
	exitFile := filepath.Join(finished, "exit")
	if err := os.WriteFile(exitFile, []byte("0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(exitFile, old, old); err != nil {
		t.Fatal(err)
	}
	command := sandbox.Command{Program: "sh", Args: []string{"-c", "exit 19"}}
	result, err := sandbox.RunDurableCommand(t.Context(), ws, "prune", command, sandbox.DurableExecOptions{})
	if err != nil || result.ExitCode != 19 {
		t.Fatalf("command result = %+v, err = %v", result, err)
	}
	if _, err := os.Stat(finished); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old finished job still present: %v", err)
	}
	if _, err := os.Stat(unfinished); err != nil {
		t.Fatalf("unfinished job was pruned: %v", err)
	}
}

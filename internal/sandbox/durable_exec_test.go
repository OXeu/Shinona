package sandbox

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type durableMockWorkspace struct {
	Workspace
	exec func(context.Context, Command) (Result, error)
}

func (w durableMockWorkspace) Exec(ctx context.Context, command Command) (Result, error) {
	return w.exec(ctx, command)
}

func TestDurableCommandValidatesBeforeExec(t *testing.T) {
	for _, tt := range []struct {
		name, key string
		command   Command
	}{
		{name: "empty key", command: Command{Program: "bash"}},
		{name: "empty program", key: "call"},
		{name: "null program", key: "call", command: Command{Program: "bash\x00"}},
		{name: "null argument", key: "call", command: Command{Program: "bash", Args: []string{"-c", "echo\x00"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := RunDurableCommand(t.Context(), nil, tt.key, tt.command, DurableExecOptions{}); err == nil {
				t.Fatal("invalid command accepted")
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := RunDurableCommand(ctx, nil, "call", Command{Program: "bash"}, DurableExecOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled command returned %v", err)
	}
}

func TestDurableCommandStartsOrReattaches(t *testing.T) {
	const dir = "/tmp/.shinona-jobs/1f6050b3fdd005dab68197535bc53fc5"
	var started, calls int
	ws := durableMockWorkspace{exec: func(_ context.Context, command Command) (Result, error) {
		calls++
		if command.Program != "sh" || command.Args[0] != "-c" || command.Args[2] != "durable-start" || command.Args[3] != dir {
			t.Fatalf("unexpected start program or arguments: %s %q", command.Program, command.Args[2:4])
		}
		if command.Args[1] != durableStartScript || command.Args[4] != durableWorkerScript {
			t.Fatal("start request did not use the durable scripts")
		}
		if started == 0 {
			want := []string{"bash", "-c", `echo "$(date)"`, "", "a\nb"}
			if !slices.Equal(command.Args[5:], want) {
				t.Fatalf("command args = %q, want %q", command.Args[5:], want)
			}
			started++
		}
		return Result{Stdout: "DONE 6 0 0\n"}, nil
	}}
	commands := []Command{{Program: "bash", Args: []string{"-c", `echo "$(date)"`, "", "a\nb"}}, {Program: "different"}}
	for _, command := range commands {
		result, err := RunDurableCommand(t.Context(), ws, "call-once", command, DurableExecOptions{})
		if err != nil || result != (Result{ExitCode: 6}) {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
	}
	if calls != 2 || started != 1 {
		t.Fatalf("start requests = %d, jobs started = %d", calls, started)
	}
}

func TestDurableCommandBacksOffAndThrottlesUpdates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		statuses := []string{"RUNNING 2 0", "RUNNING 3 0", "RUNNING 3 1", "RUNNING 3 1", "DONE 7 3 1"}
		var polls, updates []time.Duration
		var previews [][2]string
		ws := durableMockWorkspace{exec: func(ctx context.Context, command Command) (Result, error) {
			switch command.Args[2] {
			case "durable-start":
				return Result{Stdout: "RUNNING 1 0"}, nil
			case "durable-probe":
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) != durableControlTimeout {
					t.Fatalf("unexpected probe deadline: %v", deadline)
				}
				status := statuses[len(polls)]
				polls = append(polls, time.Since(start))
				return Result{Stdout: status}, nil
			case "durable-read":
				if command.Args[4] == "stderr" {
					return Result{Stdout: "w"}, nil
				}
				if len(polls) == 0 {
					return Result{Stdout: "a"}, nil
				}
				return Result{Stdout: "abc"}, nil
			default:
				t.Fatalf("unexpected operation %q", command.Args[2])
				return Result{}, nil
			}
		}}
		opts := DurableExecOptions{OnUpdate: func(stdout, stderr string) {
			updates = append(updates, time.Since(start))
			previews = append(previews, [2]string{stdout, stderr})
		}}
		result, err := RunDurableCommand(t.Context(), ws, "call", Command{Program: "bash"}, opts)
		want := Result{Stdout: "abc", Stderr: "w", ExitCode: 7, StdoutBytes: 3, StderrBytes: 1,
			StdoutPath: "/tmp/.shinona-jobs/7edb360f06acaef2cc80dba16cf563f1/stdout",
			StderrPath: "/tmp/.shinona-jobs/7edb360f06acaef2cc80dba16cf563f1/stderr"}
		if err != nil || result != want {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
		ms := time.Millisecond
		if !slices.Equal(polls, []time.Duration{150 * ms, 400 * ms, 900 * ms, 1900 * ms, 2900 * ms}) {
			t.Errorf("poll times = %v", polls)
		}
		if !slices.Equal(updates, []time.Duration{0, 900 * ms}) || !slices.Equal(previews, [][2]string{{"a", ""}, {"abc", "w"}}) {
			t.Errorf("updates = %v, previews = %q", updates, previews)
		}
	})
}

func TestDurableCommandSoftCancellationDetaches(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ws := durableMockWorkspace{exec: func(_ context.Context, command Command) (Result, error) {
		switch command.Args[2] {
		case "durable-start":
			return Result{Stdout: "RUNNING 3 0"}, nil
		case "durable-read":
			return Result{Stdout: "out"}, nil
		default:
			t.Fatalf("unexpected operation after detach: %q", command.Args[2])
			return Result{}, nil
		}
	}}
	opts := DurableExecOptions{
		OnUpdate: func(_, _ string) { cancel() },
		KillOnCancel: func(ctx context.Context) bool {
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatalf("detach callback received an active context: %v", ctx.Err())
			}
			return false
		},
	}
	result, err := RunDurableCommand(ctx, ws, "call", Command{Program: "bash"}, opts)
	if !errors.Is(err, ErrDurableDetached) || result.Stdout != "out" {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
}

func TestDurableCommandTimeoutDuringStartStopsJobAndCapturesOutput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		var operations []string
		ws := durableMockWorkspace{exec: func(controlCtx context.Context, command Command) (Result, error) {
			operation := command.Args[2]
			operations = append(operations, operation)
			switch operation {
			case "durable-start":
				time.Sleep(50 * time.Millisecond)
				if controlCtx.Err() != nil || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
					t.Fatalf("start context = %v, tool context = %v", controlCtx.Err(), ctx.Err())
				}
				return Result{Stdout: "RUNNING 3 0"}, nil
			case "durable-stop":
				deadline, ok := controlCtx.Deadline()
				if !ok || time.Until(deadline) != durableStopTimeout || command.Args[1] != durableStopScript {
					t.Fatalf("unexpected cleanup deadline or script: %v", deadline)
				}
				return Result{Stdout: "RUNNING 3 4"}, nil
			case "durable-read":
				return Result{Stdout: map[string]string{"stdout": "out", "stderr": "warn"}[command.Args[4]]}, nil
			default:
				t.Fatalf("unexpected operation %q", operation)
				return Result{}, nil
			}
		}}
		result, err := RunDurableCommand(ctx, ws, "call", Command{Program: "bash"}, DurableExecOptions{})
		if !errors.Is(err, context.DeadlineExceeded) || result.Stdout != "out" || result.Stderr != "warn" {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
		if !slices.Equal(operations, []string{"durable-start", "durable-stop", "durable-read", "durable-read"}) {
			t.Errorf("operations = %q", operations)
		}
	})
}

func TestDurableCommandLostReturnsPartialOutput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ws := durableMockWorkspace{exec: func(_ context.Context, command Command) (Result, error) {
			switch command.Args[2] {
			case "durable-start":
				return Result{Stdout: "RUNNING 0 0"}, nil
			case "durable-probe":
				return Result{Stdout: "LOST"}, nil
			case "durable-output":
				return Result{Stdout: "RUNNING 0 4"}, nil
			case "durable-read":
				if command.Args[4] != "stderr" {
					t.Fatal("empty stdout was read")
				}
				return Result{Stdout: "warn"}, nil
			default:
				t.Fatalf("unexpected operation %q", command.Args[2])
				return Result{}, nil
			}
		}}
		result, err := RunDurableCommand(t.Context(), ws, "call", Command{Program: "bash"}, DurableExecOptions{})
		if err == nil || err.Error() != "durable command terminated without an exit code" || result.Stderr != "warn" {
			t.Fatalf("result = %+v, err = %v", result, err)
		}
	})
}

func TestDurableCommandLostReturnsCaptureError(t *testing.T) {
	readErr := errors.New("read failed")
	ws := durableMockWorkspace{exec: func(_ context.Context, command Command) (Result, error) {
		switch command.Args[2] {
		case "durable-start":
			return Result{Stdout: "LOST"}, nil
		case "durable-output":
			return Result{Stdout: "RUNNING 0 4"}, nil
		case "durable-read":
			return Result{Stdout: "warn"}, readErr
		default:
			t.Fatalf("unexpected operation %q", command.Args[2])
			return Result{}, nil
		}
	}}
	result, err := RunDurableCommand(t.Context(), ws, "call", Command{Program: "bash"}, DurableExecOptions{})
	want := Result{Stderr: "warn", StderrBytes: 4, StderrPath: "/tmp/.shinona-jobs/7edb360f06acaef2cc80dba16cf563f1/stderr"}
	if !errors.Is(err, readErr) || !strings.HasPrefix(err.Error(), "durable command terminated without an exit code") || result != want {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
}

func TestDurableCommandTruncationUsesStreamSizes(t *testing.T) {
	for _, tt := range []struct {
		name, status string
		truncated    bool
	}{
		{name: "exactly at limits", status: "DONE 0 65536 16384"},
		{name: "stdout over limit", status: "DONE 0 65537 16384", truncated: true},
		{name: "stderr over limit", status: "DONE 0 65536 16385", truncated: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			limits := map[string]int{"stdout": MaxFileBytes, "stderr": DefaultOutputLimit}
			var reads []string
			var directory string
			ws := durableMockWorkspace{exec: func(_ context.Context, command Command) (Result, error) {
				if command.Args[2] == "durable-start" {
					directory = command.Args[3]
					return Result{Stdout: tt.status}, nil
				}
				stream := command.Args[4]
				limit := limits[stream]
				if command.Args[2] != "durable-read" || command.Args[5] != strconv.Itoa(limit) || command.StdoutLimit != limit {
					return Result{}, errors.New("incorrect stream capture limit")
				}
				reads = append(reads, stream)
				return Result{Stdout: strings.Repeat("\x00", limit)}, nil
			}}
			command := Command{Program: "bash", StdoutLimit: MaxFileBytes + 1}
			result, err := RunDurableCommand(t.Context(), ws, "call", command, DurableExecOptions{})
			if err != nil || result.Truncated != tt.truncated || len(result.Stdout) != MaxFileBytes || len(result.Stderr) != DefaultOutputLimit {
				t.Fatalf("stdout=%d stderr=%d truncated=%v err=%v", len(result.Stdout), len(result.Stderr), result.Truncated, err)
			}
			status, err := parseDurableStatus(tt.status)
			if err != nil || result.StdoutPath != directory+"/stdout" || result.StderrPath != directory+"/stderr" ||
				result.StdoutBytes != status.size.stdout || result.StderrBytes != status.size.stderr {
				t.Fatalf("incorrect durable stream metadata: %+v", result)
			}
			if !slices.Equal(reads, []string{"stdout", "stderr"}) {
				t.Errorf("stream reads = %q", reads)
			}
		})
	}
}

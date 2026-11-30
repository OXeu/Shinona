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
			if _, err := StartDurableCommand(t.Context(), nil, tt.key, tt.command); err == nil {
				t.Fatal("invalid command accepted by start")
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := RunDurableCommand(ctx, nil, "call", Command{Program: "bash"}, DurableExecOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled command returned %v", err)
	}
	if _, err := StartDurableCommand(ctx, nil, "call", Command{Program: "sh"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled start returned %v", err)
	}
	if _, err := ProbeDurableCommand(ctx, nil, "call", 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled probe returned %v", err)
	}
	if _, err := ProbeDurableCommand(t.Context(), nil, "", 0); err == nil {
		t.Fatal("probe accepted an empty key")
	}
}

func TestStartAndProbeDurableCommand(t *testing.T) {
	const dir = "/tmp/.shinona-jobs/1f6050b3fdd005dab68197535bc53fc5"
	steps := []struct{ operation, output string }{
		{"durable-start", "RUNNING 1 0"},
		{"durable-probe", "RUNNING 2 0"},
		{"durable-probe", "DONE 5 4 4"},
		{"durable-read", "out"},
		{"durable-read", "warn"},
	}
	calls := 0
	ws := durableMockWorkspace{exec: func(_ context.Context, command Command) (Result, error) {
		operation := command.Args[2]
		if calls >= len(steps) || operation != steps[calls].operation || command.Args[3] != dir {
			t.Fatalf("unexpected operation %q in %q on call %d", operation, command.Args[3], calls)
		}
		if calls == 3 && (command.StdoutLimit != 3 || command.Args[4] != "stdout" || command.Args[5] != "3") {
			t.Fatalf("stdout capture command = %+v", command)
		}
		if calls == 4 && (command.StdoutLimit != DefaultOutputLimit || command.Args[4] != "stderr") {
			t.Fatalf("stderr capture command = %+v", command)
		}
		result := Result{Stdout: steps[calls].output}
		calls++
		return result, nil
	}}
	snapshot, err := StartDurableCommand(t.Context(), ws, "call-once", Command{Program: "sh", StdoutLimit: 3})
	if err != nil || snapshot != (DurableSnapshot{State: DurableRunning}) || calls != 1 {
		t.Fatalf("start = %+v, %v, after %d calls", snapshot, err, calls)
	}
	snapshot, err = ProbeDurableCommand(t.Context(), ws, "call-once", 3)
	if err != nil || snapshot != (DurableSnapshot{State: DurableRunning}) || calls != 2 {
		t.Fatalf("first probe = %+v, %v, after %d calls", snapshot, err, calls)
	}
	snapshot, err = ProbeDurableCommand(t.Context(), ws, "call-once", 3)
	want := DurableSnapshot{State: DurableDone, Result: Result{ExitCode: 5, Stdout: "out", Stderr: "warn", Truncated: true}}
	if err != nil || snapshot != want || calls != len(steps) {
		t.Fatalf("second probe = %+v, %v, after %d calls", snapshot, err, calls)
	}
}

func TestStartDurableCommandCapturesImmediateCompletion(t *testing.T) {
	var calls []string
	ws := durableMockWorkspace{exec: func(_ context.Context, command Command) (Result, error) {
		operation := command.Args[2]
		calls = append(calls, operation)
		switch operation {
		case "durable-start":
			return Result{Stdout: "DONE 7 3 0"}, nil
		case "durable-read":
			if command.StdoutLimit != DefaultOutputLimit || command.Args[4] != "stdout" {
				t.Fatalf("unexpected read command %+v", command)
			}
			return Result{Stdout: "ok\n"}, nil
		default:
			t.Fatalf("unexpected operation %q", operation)
			return Result{}, nil
		}
	}}
	snapshot, err := StartDurableCommand(t.Context(), ws, "call", Command{Program: "sh"})
	want := DurableSnapshot{State: DurableDone, Result: Result{ExitCode: 7, Stdout: "ok\n"}}
	if err != nil || snapshot != want || !slices.Equal(calls, []string{"durable-start", "durable-read"}) {
		t.Fatalf("start = %+v, %v, calls %v", snapshot, err, calls)
	}
}

func TestNonBlockingDurableCommandLost(t *testing.T) {
	readErr := errors.New("read failed")
	for _, tt := range []struct {
		name      string
		operation string
		size      string
		partial   string
		err       error
	}{
		{name: "start", operation: "durable-start", size: "1", partial: "a"},
		{name: "probe", operation: "durable-probe", size: "1", partial: "b"},
		{name: "missing job", operation: "durable-probe", size: "0"},
		{name: "capture error", operation: "durable-probe", size: "1", partial: "c", err: readErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls []string
			ws := durableMockWorkspace{exec: func(_ context.Context, command Command) (Result, error) {
				operation := command.Args[2]
				calls = append(calls, operation)
				switch operation {
				case tt.operation:
					return Result{Stdout: "LOST"}, nil
				case "durable-output":
					return Result{Stdout: "RUNNING 0 " + tt.size}, nil
				case "durable-read":
					return Result{Stdout: tt.partial}, tt.err
				default:
					t.Fatalf("unexpected operation %q", operation)
					return Result{}, nil
				}
			}}
			var snapshot DurableSnapshot
			var err error
			if tt.operation == "durable-start" {
				snapshot, err = StartDurableCommand(t.Context(), ws, "call", Command{Program: "sh"})
			} else {
				snapshot, err = ProbeDurableCommand(t.Context(), ws, "call", MaxFileBytes+1)
			}
			want := DurableSnapshot{State: DurableLost, Result: Result{Stderr: tt.partial}}
			if err == nil || !strings.HasPrefix(err.Error(), "durable command terminated without an exit code") || snapshot != want {
				t.Fatalf("lost snapshot = %+v, %v", snapshot, err)
			}
			if tt.err != nil && !errors.Is(err, tt.err) {
				t.Fatalf("capture error missing from %v", err)
			}
			wantCalls := []string{tt.operation, "durable-output"}
			if tt.partial != "" {
				wantCalls = append(wantCalls, "durable-read")
			}
			if !slices.Equal(calls, wantCalls) {
				t.Fatalf("calls = %v, want %v", calls, wantCalls)
			}
		})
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
		if err != nil || result != (Result{Stdout: "abc", Stderr: "w", ExitCode: 7}) {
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
			ws := durableMockWorkspace{exec: func(_ context.Context, command Command) (Result, error) {
				if command.Args[2] == "durable-start" {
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
			if !slices.Equal(reads, []string{"stdout", "stderr"}) {
				t.Errorf("stream reads = %q", reads)
			}
		})
	}
}

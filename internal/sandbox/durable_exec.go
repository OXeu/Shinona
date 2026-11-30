package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	durableJobRoot        = "/tmp/.shinona-jobs"
	durableControlTimeout = 15 * time.Second
	durableStopTimeout    = 10 * time.Second
	durableUpdateInterval = 500 * time.Millisecond
)

// DurableState describes the state of a command retained in a sandbox.
type DurableState string

const (
	DurableRunning DurableState = "RUNNING"
	DurableDone    DurableState = "DONE"
	DurableLost    DurableState = "LOST"
)

// DurableSnapshot carries captured output for a completed or lost command.
type DurableSnapshot struct {
	State  DurableState
	Result Result
}

type durableExecution struct {
	workspace   Workspace
	directory   string
	stdoutLimit int
}

type durableOutputSize struct {
	stdout, stderr int64
}

type durableStatus struct {
	state    DurableState
	exitCode int
	size     durableOutputSize
}

// RunDurableCommand starts a command once per key while its job directory is
// retained, and waits for the result of that command on subsequent calls.
func RunDurableCommand(ctx context.Context, ws Workspace, key string, command Command, opts DurableExecOptions) (Result, error) {
	job, err := prepareDurableCommand(ctx, ws, key, command)
	if err != nil {
		return Result{}, err
	}
	status, err := job.start(ctx, command)
	var result Result
	if err == nil {
		result, err = job.poll(ctx, status, opts.OnUpdate)
	}
	if ctx.Err() != nil {
		return job.cancel(ctx, opts, result)
	}
	return result, err
}

// StartDurableCommand starts or reattaches to a keyed job and returns its current state.
func StartDurableCommand(ctx context.Context, ws Workspace, key string, command Command) (DurableSnapshot, error) {
	job, err := prepareDurableCommand(ctx, ws, key, command)
	if err != nil {
		return DurableSnapshot{}, err
	}
	status, err := job.start(ctx, command)
	if err != nil {
		return DurableSnapshot{}, err
	}
	return job.snapshot(ctx, status, Result{})
}

// ProbeDurableCommand checks an existing keyed job and captures output when it stops.
func ProbeDurableCommand(ctx context.Context, ws Workspace, key string, stdoutLimit int) (DurableSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return DurableSnapshot{}, err
	}
	if err := validateDurableKey(key); err != nil {
		return DurableSnapshot{}, err
	}
	job := newDurableExecution(ws, key, (Command{StdoutLimit: stdoutLimit}).OutputLimit())
	status, err := job.query(ctx, "durable-probe", durableProbeScript)
	if err != nil {
		return DurableSnapshot{}, err
	}
	return job.snapshot(ctx, status, Result{})
}

func prepareDurableCommand(ctx context.Context, ws Workspace, key string, command Command) (durableExecution, error) {
	if err := ctx.Err(); err != nil {
		return durableExecution{}, err
	}
	if err := validateDurableCommand(key, command); err != nil {
		return durableExecution{}, err
	}
	return newDurableExecution(ws, key, command.OutputLimit()), nil
}

func newDurableExecution(ws Workspace, key string, stdoutLimit int) durableExecution {
	digest := sha256.Sum256([]byte(key))
	return durableExecution{
		workspace: ws, directory: durableJobRoot + "/" + hex.EncodeToString(digest[:16]), stdoutLimit: stdoutLimit,
	}
}

func validateDurableKey(key string) error {
	if key == "" {
		return errors.New("durable command key is empty")
	}
	return nil
}

func validateDurableCommand(key string, command Command) error {
	if err := validateDurableKey(key); err != nil {
		return err
	}
	if command.Program == "" {
		return errors.New("durable command program is empty")
	}
	hasNull := func(arg string) bool { return strings.ContainsRune(arg, 0) }
	if hasNull(command.Program) || slices.ContainsFunc(command.Args, hasNull) {
		return errors.New("durable command arguments cannot contain a null character")
	}
	return nil
}

func (job durableExecution) start(ctx context.Context, command Command) (durableStatus, error) {
	startCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), durableControlTimeout)
	defer cancel()
	args := append([]string{durableWorkerScript, command.Program}, command.Args...)
	return job.query(startCtx, "durable-start", durableStartScript, args...)
}

func (job durableExecution) poll(ctx context.Context, status durableStatus, onUpdate func(string, string)) (Result, error) {
	intervals := [...]time.Duration{150 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond, time.Second}
	var progress durableProgress
	for index := 0; ; index = min(index+1, len(intervals)-1) {
		if err := ctx.Err(); err != nil {
			return progress.preview, err
		}
		if status.state != DurableRunning {
			snapshot, err := job.snapshot(ctx, status, progress.preview)
			return snapshot.Result, err
		}
		progress.update(ctx, job, status, onUpdate)
		if err := waitDurablePoll(ctx, intervals[index]); err != nil {
			return progress.preview, err
		}
		var err error
		status, err = job.query(ctx, "durable-probe", durableProbeScript)
		if err != nil {
			return progress.preview, err
		}
	}
}

func (job durableExecution) snapshot(ctx context.Context, status durableStatus, preview Result) (DurableSnapshot, error) {
	snapshot := DurableSnapshot{State: status.state}
	var err error
	switch status.state {
	case DurableDone:
		snapshot.Result, err = job.capture(ctx, status)
	case DurableLost:
		snapshot.Result, err = job.partial(ctx, "durable-output", durableOutputScript, preview)
		err = errors.Join(errors.New("durable command terminated without an exit code"), err)
	}
	return snapshot, err
}

type durableProgress struct {
	size       durableOutputSize
	nextUpdate time.Time
	preview    Result
}

func (p *durableProgress) update(ctx context.Context, job durableExecution, status durableStatus, onUpdate func(string, string)) {
	if onUpdate == nil || status.size == p.size || time.Now().Before(p.nextUpdate) {
		return
	}
	preview, err := job.capture(ctx, status)
	p.nextUpdate = time.Now().Add(durableUpdateInterval)
	if err == nil {
		p.size, p.preview = status.size, preview
		onUpdate(preview.Stdout, preview.Stderr)
	}
}

func waitDurablePoll(ctx context.Context, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (job durableExecution) cancel(ctx context.Context, opts DurableExecOptions, preview Result) (Result, error) {
	if opts.KillOnCancel != nil && !opts.KillOnCancel(ctx) {
		return preview, ErrDurableDetached
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), durableStopTimeout)
	defer cancel()
	partial, _ := job.partial(cleanupCtx, "durable-stop", durableStopScript, preview)
	return partial, ctx.Err()
}

func (job durableExecution) partial(ctx context.Context, name, script string, preview Result) (Result, error) {
	status, err := job.query(ctx, name, script)
	if err != nil {
		return preview, err
	}
	result, err := job.capture(ctx, status)
	if err != nil {
		if result.Stdout == "" {
			result.Stdout = preview.Stdout
		}
		if result.Stderr == "" {
			result.Stderr = preview.Stderr
		}
		result.Truncated = result.Truncated || preview.Truncated
	}
	return result, err
}

func (job durableExecution) query(ctx context.Context, name, script string, args ...string) (durableStatus, error) {
	result, err := job.exec(ctx, name, script, DefaultOutputLimit, args...)
	if err != nil {
		return durableStatus{}, err
	}
	return parseDurableStatus(result.Stdout)
}

func parseDurableStatus(output string) (durableStatus, error) {
	fields := strings.Fields(output)
	invalid := errors.New("invalid durable command status")
	var status durableStatus
	switch {
	case len(fields) == 1 && DurableState(fields[0]) == DurableLost:
		return durableStatus{state: DurableLost}, nil
	case len(fields) == 3 && DurableState(fields[0]) == DurableRunning:
		status.state = DurableRunning
	case len(fields) == 4 && DurableState(fields[0]) == DurableDone:
		code, err := strconv.Atoi(fields[1])
		if err != nil || code < 0 {
			return durableStatus{}, invalid
		}
		status.state, status.exitCode = DurableDone, code
	default:
		return durableStatus{}, invalid
	}
	stdout, outErr := strconv.ParseInt(fields[len(fields)-2], 10, 64)
	stderr, errErr := strconv.ParseInt(fields[len(fields)-1], 10, 64)
	if outErr != nil || errErr != nil || stdout < 0 || stderr < 0 {
		return durableStatus{}, invalid
	}
	status.size = durableOutputSize{stdout: stdout, stderr: stderr}
	return status, nil
}

func (job durableExecution) capture(ctx context.Context, status durableStatus) (Result, error) {
	stdout, outErr := job.readStream(ctx, "stdout", status.size.stdout, job.stdoutLimit)
	stderr, errErr := job.readStream(ctx, "stderr", status.size.stderr, DefaultOutputLimit)
	return Result{
		ExitCode: status.exitCode,
		Stdout:   stdout.Stdout,
		Stderr:   stderr.Stdout,
		Truncated: stdout.Truncated || stderr.Truncated || status.size.stdout > int64(job.stdoutLimit) ||
			status.size.stderr > DefaultOutputLimit,
	}, errors.Join(outErr, errErr)
}

func (job durableExecution) readStream(ctx context.Context, stream string, size int64, limit int) (Result, error) {
	if size == 0 {
		return Result{}, nil
	}
	return job.exec(ctx, "durable-read", durableReadScript, limit, stream, strconv.Itoa(limit))
}

func (job durableExecution) exec(ctx context.Context, name, script string, limit int, args ...string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, durableControlTimeout)
	defer cancel()
	result, err := job.workspace.Exec(ctx, Command{
		Program: "sh", Args: append([]string{"-c", script, name, job.directory}, args...), StdoutLimit: limit,
	})
	if err != nil {
		return result, fmt.Errorf("%s: %w", name, err)
	}
	if result.ExitCode != 0 {
		return result, fmt.Errorf("%s exited with status %d: %s", name, result.ExitCode, strings.TrimSpace(result.Stderr))
	}
	return result, nil
}

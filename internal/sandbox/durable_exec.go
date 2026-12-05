package sandbox

import (
	"cmp"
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

type durableState string

const (
	durableRunning durableState = "RUNNING"
	durableDone    durableState = "DONE"
	durableLost    durableState = "LOST"
)

type durableExecution struct {
	workspace   Workspace
	directory   string
	stdoutLimit int
}

type durableOutputSize struct {
	stdout, stderr int64
}

type durableStatus struct {
	state    durableState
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

func prepareDurableCommand(ctx context.Context, ws Workspace, key string, command Command) (durableExecution, error) {
	if err := ctx.Err(); err != nil {
		return durableExecution{}, err
	}
	if err := validateDurableCommand(key, command); err != nil {
		return durableExecution{}, err
	}
	digest := sha256.Sum256([]byte(key))
	return durableExecution{
		workspace: ws, directory: durableJobRoot + "/" + hex.EncodeToString(digest[:16]), stdoutLimit: command.OutputLimit(),
	}, nil
}

func validateDurableCommand(key string, command Command) error {
	if key == "" {
		return errors.New("durable command key is empty")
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
		switch status.state {
		case durableDone:
			return job.capture(ctx, status)
		case durableLost:
			result, err := job.partial(ctx, "durable-output", durableOutputScript, progress.preview)
			return result, errors.Join(errors.New("durable command terminated without an exit code"), err)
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
		result.Stdout = cmp.Or(result.Stdout, preview.Stdout)
		result.Stderr = cmp.Or(result.Stderr, preview.Stderr)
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
	case len(fields) == 1 && durableState(fields[0]) == durableLost:
		return durableStatus{state: durableLost}, nil
	case len(fields) == 3 && durableState(fields[0]) == durableRunning:
		status.state = durableRunning
	case len(fields) == 4 && durableState(fields[0]) == durableDone:
		code, err := strconv.Atoi(fields[1])
		if err != nil || code < 0 {
			return durableStatus{}, invalid
		}
		status.state, status.exitCode = durableDone, code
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
	result := Result{
		StdoutBytes: status.size.stdout, StderrBytes: status.size.stderr,
		ExitCode: status.exitCode,
		Stdout:   stdout.Stdout,
		Stderr:   stderr.Stdout,
		Truncated: stdout.Truncated || stderr.Truncated || status.size.stdout > int64(job.stdoutLimit) ||
			status.size.stderr > DefaultOutputLimit,
	}
	if status.size.stdout > 0 {
		result.StdoutPath = job.directory + "/stdout"
	}
	if status.size.stderr > 0 {
		result.StderrPath = job.directory + "/stderr"
	}
	return result, errors.Join(outErr, errErr)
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

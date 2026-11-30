package run

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/timing"
)

func (t *TerminalSession) run(provider sandbox.ProjectProvider, spec sandbox.Spec, limits WorkspaceTimeouts, logger *slog.Logger) error {
	ctx, phases := timing.WithRecorder(t.ctx)
	logTimings := sync.OnceFunc(func() { logger.Debug("terminal startup timing", "phases", phases) })
	defer logTimings()
	// Keep the context used to open the PTY for the shell's lifetime.
	startup := time.AfterFunc(limits.Lifecycle, func() { t.cancel(errTerminalStartTimeout) })
	defer startup.Stop()
	acquire := timing.Start(ctx, "sandbox_acquire")
	workspace, err := provider.Acquire(ctx, spec)
	acquire()
	if err != nil {
		return err
	}
	defer func() { _ = limits.closeResource(context.WithoutCancel(t.ctx), logger, workspace.Close) }()
	terminal, ok := workspace.(sandbox.TerminalWorkspace)
	if !ok {
		startup.Stop()
		return ErrTerminalUnavailable
	}
	open := timing.Start(ctx, "pty_open")
	shell, err := terminal.OpenTerminal(ctx, sandbox.TerminalSize{Cols: 80, Rows: 24})
	startedInTime := startup.Stop()
	open()
	logTimings()
	if err != nil {
		return err
	}
	defer func() { _ = limits.closeResource(context.WithoutCancel(t.ctx), logger, shell.Close) }()
	if !startedInTime {
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	t.mu.Lock()
	t.shell = shell
	t.state = TerminalRunning
	t.signal()
	t.mu.Unlock()

	var buffer [sandbox.TerminalChunkSize]byte
	for {
		n, err := shell.Read(buffer[:])
		if n > 0 {
			t.appendOutput(buffer[:n])
		}
		if err != nil {
			return err
		}
	}
}

func (t *TerminalSession) signal() {
	close(t.changed)
	t.changed = make(chan struct{})
}

func (t *TerminalSession) appendOutput(data []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.history == nil {
		t.history = make([]byte, terminalHistorySize)
	}
	start := int(t.end % terminalHistorySize)
	n := copy(t.history[start:], data)
	copy(t.history, data[n:])
	t.end += uint64(len(data))
	t.signal()
}

// ReplayEnd is the byte offset where output already produced at attach ends.
func (t *TerminalSession) ReplayEnd() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.end
}

// Output reads the retained byte stream by offset. A new viewer starts at
// offset zero and a slow viewer resumes at the oldest bytes still retained.
// A replay boundary limits the bytes copied even if the oldest retained byte
// has already advanced past that boundary.
func (t *TerminalSession) Output(offset uint64, buffer []byte, replayEnd *uint64) (uint64, int, TerminalState, <-chan struct{}) {
	t.mu.Lock()
	defer t.mu.Unlock()
	offset = min(t.end, max(offset, t.end-min(t.end, terminalHistorySize)))
	end := t.end
	if replayEnd != nil {
		end = min(end, *replayEnd)
	}
	n := min(int(max(end, offset)-offset), len(buffer))
	if n > 0 {
		start := int(offset % terminalHistorySize)
		first := copy(buffer[:n], t.history[start:])
		copy(buffer[first:n], t.history)
	}
	return offset + uint64(n), n, t.state, t.changed
}

func (t *TerminalSession) Input(ctx context.Context, data []byte) error {
	shell := t.runningShell()
	if shell == nil {
		return ErrTerminalUnavailable
	}
	return shell.Input(ctx, data)
}

func (t *TerminalSession) Resize(ctx context.Context, size sandbox.TerminalSize) error {
	shell := t.runningShell()
	if shell == nil {
		return ErrTerminalUnavailable
	}
	return shell.Resize(ctx, size)
}

func (t *TerminalSession) runningShell() sandbox.Terminal {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state != TerminalRunning || t.ctx.Err() != nil {
		return nil
	}
	return t.shell
}

package run

import (
	"context"
	"errors"
	"time"
)

const terminalStartingPollDelay = 20 * time.Millisecond

var terminalPollDelays = [...]time.Duration{
	100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond,
	800 * time.Millisecond, 1500 * time.Millisecond, 2500 * time.Millisecond,
}

type terminalPollFunc func(context.Context, *cachedTerminal, uint64) (TerminalPollResult, error)

// startWorker runs with the cache locked.
func (c *terminalCache) startWorker(entry *cachedTerminal, poll terminalPollFunc) {
	if entry.cancel != nil || entry.err != nil || !entry.settledAt.IsZero() {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	entry.cancel = cancel
	done := make(chan struct{})
	if c.workers == nil {
		c.workers = make(map[chan struct{}]struct{})
	}
	c.workers[done] = struct{}{}
	go c.runWorker(ctx, entry, done, poll)
}

func (c *terminalCache) runWorker(ctx context.Context, entry *cachedTerminal, done chan struct{}, poll terminalPollFunc) {
	idleTimer := c.startIdleTimer(ctx, entry)
	defer c.finishWorker(entry, done, idleTimer)

	var idle int
	for ctx.Err() == nil {
		offset, revision, ok := c.nextPoll(entry)
		if !ok {
			return
		}
		result, err := poll(ctx, entry, offset)
		result, stop := c.recordPoll(entry, result, err, revision)
		if stop {
			return
		}
		if result.More {
			idle = 0
			continue
		}
		var delay time.Duration
		delay, idle = terminalPollDelay(result, idle)
		if waitForTerminalPoll(ctx, entry.wake, delay) {
			idle = 0
		}
	}
}

func (c *terminalCache) startIdleTimer(ctx context.Context, entry *cachedTerminal) *time.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	var timer *time.Timer
	timer = time.AfterFunc(time.Until(entry.lastPoll.Add(terminalIdleTTL)), func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if ctx.Err() != nil || !entry.settledAt.IsZero() {
			return
		}
		if remaining := time.Until(entry.lastPoll.Add(terminalIdleTTL)); remaining > 0 {
			timer.Reset(remaining)
		} else {
			c.evict(entry.terminalKey, entry)
		}
	})
	return timer
}

func (c *terminalCache) finishWorker(entry *cachedTerminal, done chan struct{}, idleTimer *time.Timer) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry.cancel()
	idleTimer.Stop()
	entry.cancel = nil
	delete(c.workers, done)
	close(done)
}

func (c *terminalCache) nextPoll(entry *cachedTerminal) (offset, revision uint64, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.polling(entry) {
		return 0, 0, false
	}
	if entry.expired(time.Now()) {
		c.evict(entry.terminalKey, entry)
		return 0, 0, false
	}
	return entry.endOffset(), entry.inputRevision, true
}

func (c *terminalCache) recordPoll(entry *cachedTerminal, result TerminalPollResult, err error, revision uint64,
) (TerminalPollResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.polling(entry) {
		return TerminalPollResult{}, true
	}
	return entry.recordPoll(result, err, revision)
}

func (c *terminalCache) polling(entry *cachedTerminal) bool {
	return c.entries[entry.terminalKey] == entry && entry.settledAt.IsZero()
}

func terminalPollDelay(result TerminalPollResult, idle int) (time.Duration, int) {
	switch {
	case result.State == TerminalStarting:
		return terminalStartingPollDelay, 0
	case len(result.Data) > 0:
		return terminalPollDelays[0], 0
	default:
		return terminalPollDelays[idle], min(idle+1, len(terminalPollDelays)-1)
	}
}

func (e *cachedTerminal) recordPoll(result TerminalPollResult, err error, inputRevision uint64) (TerminalPollResult, bool) {
	// An input snapshot can advance the cache while the poll is in flight.
	if inputRevision != e.inputRevision && (err != nil || result.Offset <= e.endOffset()) {
		return TerminalPollResult{More: e.more}, false
	}
	if err != nil {
		if errors.Is(err, ErrTerminalNotFound) || errors.Is(err, ErrSession) || errors.Is(err, ErrTerminalUnavailable) {
			e.err = err
			return TerminalPollResult{}, true
		}
		return TerminalPollResult{}, false
	}
	e.merge(result)
	return result, !e.settledAt.IsZero()
}

func waitForTerminalPoll(ctx context.Context, wake <-chan struct{}, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-wake:
		return true
	case <-timer.C:
	}
	return false
}

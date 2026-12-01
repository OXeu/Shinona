package run

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

const (
	maxCachedTerminals        = 256
	terminalIdleTTL           = 30 * time.Second
	terminalSettledTTL        = 60 * time.Second
	terminalStartingPollDelay = 20 * time.Millisecond
)

var terminalPollDelays = [...]time.Duration{
	100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond,
	800 * time.Millisecond, 1500 * time.Millisecond, 2500 * time.Millisecond,
}

type terminalKey struct {
	owner, sessionID, terminalID string
}

// The cache mutex protects the entries and their mutable fields.
type terminalCache struct {
	mu        sync.Mutex
	entries   map[terminalKey]*cachedTerminal
	workers   map[chan struct{}]struct{}
	revisions map[string]terminalCacheRevision
	closed    bool
}

type terminalCacheRevision struct {
	generation uint64
	inFlight   int
}

type cachedTerminal struct {
	terminalKey
	projectID     string
	state         TerminalState
	synced        bool
	baseOffset    uint64
	buf           []byte
	truncated     bool
	more          bool
	err           error
	lastPoll      time.Time
	wake          chan struct{}
	cancel        context.CancelFunc
	done          chan struct{}
	settledAt     time.Time
	inputRevision uint64
}

func (s *Service) PollTerminal(ctx context.Context, owner, sessionID, terminalID string, offset uint64) (TerminalPollResult, error) {
	cache := &s.terminalCache
	key := terminalKey{owner, sessionID, terminalID}
	cache.mu.Lock()
	if cache.closed {
		cache.mu.Unlock()
		return TerminalPollResult{}, ErrTerminalUnavailable
	}
	now := time.Now()
	if entry := cache.entries[key]; entry != nil {
		if !entry.expired(now) {
			result, err := s.readCachedTerminal(entry, offset, now)
			cache.mu.Unlock()
			return result, err
		}
		cache.evict(key, entry)
	}
	cache.mu.Unlock()

	revision := cache.beginLookup(owner)
	defer cache.endLookup(owner)
	ctx, cancel := context.WithTimeout(ctx, s.workspace.Operation)
	defer cancel()
	projectID, err := s.stores.Sessions.SessionProject(ctx, owner, sessionID)
	if err != nil {
		return TerminalPollResult{}, err
	}

	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.closed {
		return TerminalPollResult{}, ErrTerminalUnavailable
	}
	if cache.revisions[owner].generation == revision {
		entry := cache.findOrCreate(key, projectID, offset)
		entry.lastPoll = time.Now()
		s.startTerminalWorker(entry)
	}
	return TerminalPollResult{State: TerminalStarting, Offset: offset}, nil
}

func (s *Service) readCachedTerminal(entry *cachedTerminal, offset uint64, now time.Time) (TerminalPollResult, error) {
	entry.lastPoll = now
	// Deliver a fatal poll error once the reader has drained the cached bytes.
	if entry.err != nil && (!entry.synced || offset >= entry.endOffset()) {
		s.terminalCache.evict(entry.terminalKey, entry)
		return TerminalPollResult{}, entry.err
	}
	s.startTerminalWorker(entry)
	if !entry.synced {
		return TerminalPollResult{State: TerminalStarting, Offset: offset}, nil
	}

	end := entry.endOffset()
	result := TerminalPollResult{State: entry.state, Offset: max(offset, end), More: entry.more}
	if offset >= end {
		return result, nil
	}
	start := max(offset, entry.baseOffset)
	result.Offset = start + min(end-start, sandbox.TerminalPollChunkSize)
	result.Data = slices.Clone(entry.buf[start-entry.baseOffset : result.Offset-entry.baseOffset])
	result.More = entry.more || result.Offset < end || entry.err != nil
	result.Truncated = offset < entry.baseOffset || entry.truncated && offset == entry.baseOffset
	return result, nil
}

func (c *terminalCache) beginLookup(owner string) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.revisions == nil {
		c.revisions = make(map[string]terminalCacheRevision)
	}
	revision := c.revisions[owner]
	revision.inFlight++
	c.revisions[owner] = revision
	return revision.generation
}

func (c *terminalCache) endLookup(owner string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	revision := c.revisions[owner]
	revision.inFlight--
	if revision.inFlight == 0 {
		delete(c.revisions, owner)
	} else {
		c.revisions[owner] = revision
	}
}

// findOrCreate runs with the cache locked. Expired entries are reclaimed on
// insertion, and under pressure the least recently used entry is cancelled.
func (c *terminalCache) findOrCreate(key terminalKey, projectID string, offset uint64) *cachedTerminal {
	now := time.Now()
	if entry := c.entries[key]; entry != nil && !entry.expired(now) {
		return entry
	}
	var oldest *cachedTerminal
	for key, entry := range c.entries {
		if entry.expired(now) {
			c.evict(key, entry)
		} else if oldest == nil || entry.lastPoll.Before(oldest.lastPoll) {
			oldest = entry
		}
	}
	if len(c.entries) >= maxCachedTerminals {
		c.evict(oldest.terminalKey, oldest)
	}
	entry := &cachedTerminal{
		terminalKey: key, projectID: projectID, state: TerminalStarting, baseOffset: offset,
		lastPoll: now, wake: make(chan struct{}, 1),
	}
	if c.entries == nil {
		c.entries = make(map[terminalKey]*cachedTerminal)
	}
	c.entries[key] = entry
	return entry
}

func (c *terminalCache) evict(key terminalKey, entry *cachedTerminal) {
	delete(c.entries, key)
	if entry.cancel != nil {
		entry.cancel()
	}
}

func (c *terminalCache) evictMatching(owner string, match func(*cachedTerminal) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// An ownership lookup or terminal mutation that started before this
	// cleanup must not repopulate the cache with an obsolete entry.
	if revision, ok := c.revisions[owner]; ok {
		revision.generation++
		c.revisions[owner] = revision
	}
	for key, entry := range c.entries {
		if key.owner == owner && match(entry) {
			c.evict(key, entry)
		}
	}
}

func (e *cachedTerminal) expired(now time.Time) bool {
	if !e.settledAt.IsZero() {
		return now.Sub(e.settledAt) >= terminalSettledTTL
	}
	return now.Sub(e.lastPoll) >= terminalIdleTTL
}

func (e *cachedTerminal) endOffset() uint64 {
	return e.baseOffset + uint64(len(e.buf))
}

func (e *cachedTerminal) merge(result TerminalPollResult) {
	end := e.endOffset()
	start := result.Offset - uint64(len(result.Data))
	if e.synced && (result.Offset < end || !e.settledAt.IsZero()) {
		return
	}
	if !e.synced || start > end {
		e.truncated = e.truncated || start > end
		e.buf = e.buf[:0]
		e.baseOffset, end = start, start
	}

	e.truncated = e.truncated || result.Truncated
	e.appendOutput(result.Data[max(start, end)-start:])
	e.synced, e.more = true, result.More
	if e.state != TerminalRunning || result.State != TerminalStarting {
		e.state = result.State
	}
	if (e.state == TerminalExited || e.state == TerminalFailed) && !e.more && e.settledAt.IsZero() {
		e.settledAt = time.Now()
	}
}

func (e *cachedTerminal) appendOutput(data []byte) {
	// Each sandbox snapshot is bounded by TerminalPollChunkSize.
	const capacity = sandbox.TerminalHistorySize
	if extra := len(e.buf) + len(data) - capacity; extra > 0 {
		copy(e.buf, e.buf[extra:])
		e.buf = e.buf[:len(e.buf)-extra]
		e.baseOffset += uint64(extra)
		e.truncated = true
	}
	if needed := len(e.buf) + len(data); needed > cap(e.buf) {
		buf := make([]byte, len(e.buf), min(capacity, max(needed, 2*cap(e.buf))))
		copy(buf, e.buf)
		e.buf = buf
	}
	e.buf = append(e.buf, data...)
}

func (e *cachedTerminal) signal() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func (s *Service) startTerminalWorker(entry *cachedTerminal) {
	if entry.cancel != nil || entry.err != nil || !entry.settledAt.IsZero() {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	entry.cancel, entry.done = cancel, make(chan struct{})
	cache := &s.terminalCache
	if cache.workers == nil {
		cache.workers = make(map[chan struct{}]struct{})
	}
	cache.workers[entry.done] = struct{}{}
	go s.runTerminalWorker(ctx, entry, entry.done)
}

func (s *Service) runTerminalWorker(ctx context.Context, entry *cachedTerminal, done chan struct{}) {
	cache := &s.terminalCache
	var idleTimer *time.Timer
	cache.mu.Lock()
	idleTimer = time.AfterFunc(time.Until(entry.lastPoll.Add(terminalIdleTTL)), func() {
		cache.mu.Lock()
		defer cache.mu.Unlock()
		if ctx.Err() != nil || !entry.settledAt.IsZero() {
			return
		}
		if remaining := time.Until(entry.lastPoll.Add(terminalIdleTTL)); remaining > 0 {
			idleTimer.Reset(remaining)
		} else {
			cache.evict(entry.terminalKey, entry)
		}
	})
	cache.mu.Unlock()
	defer func() {
		cache.mu.Lock()
		defer cache.mu.Unlock()
		entry.cancel()
		idleTimer.Stop()
		entry.cancel = nil
		delete(cache.workers, done)
		close(done)
	}()

	var idle int
	for ctx.Err() == nil {
		cache.mu.Lock()
		if cache.entries[entry.terminalKey] != entry || !entry.settledAt.IsZero() {
			cache.mu.Unlock()
			return
		}
		if entry.expired(time.Now()) {
			cache.evict(entry.terminalKey, entry)
			cache.mu.Unlock()
			return
		}
		offset, inputRevision := entry.endOffset(), entry.inputRevision
		cache.mu.Unlock()

		result, err := s.pollSandboxTerminal(ctx, entry, offset)
		cache.mu.Lock()
		if cache.entries[entry.terminalKey] != entry || !entry.settledAt.IsZero() {
			cache.mu.Unlock()
			return
		}
		result, stop := entry.recordPoll(result, err, inputRevision)
		cache.mu.Unlock()
		if stop {
			return
		}

		if result.More {
			idle = 0
			continue
		}
		delay := terminalPollDelays[idle]
		if result.State == TerminalStarting {
			idle, delay = 0, terminalStartingPollDelay
		} else if len(result.Data) > 0 {
			idle, delay = 0, terminalPollDelays[0]
		} else {
			idle = min(idle+1, len(terminalPollDelays)-1)
		}
		if waitForTerminalPoll(ctx, entry.wake, delay) {
			idle = 0
		}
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

// CloseTerminals stops local polling workers and waits for their workspace cleanup.
func (s *Service) CloseTerminals(ctx context.Context) error {
	cache := &s.terminalCache
	cache.mu.Lock()
	cache.closed = true
	for key, entry := range cache.entries {
		cache.evict(key, entry)
	}
	workers := make([]chan struct{}, 0, len(cache.workers))
	for done := range cache.workers {
		workers = append(workers, done)
	}
	cache.mu.Unlock()

	for _, done := range workers {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

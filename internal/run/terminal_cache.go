package run

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

const (
	maxCachedTerminals = 256
	terminalIdleTTL    = 30 * time.Second
	terminalSettledTTL = 60 * time.Second
)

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
	settledAt     time.Time
	inputRevision uint64
}

func (c *terminalCache) read(key terminalKey, offset uint64, poll terminalPollFunc) (TerminalPollResult, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return TerminalPollResult{}, true, ErrTerminalUnavailable
	}
	entry := c.entries[key]
	if entry == nil {
		return TerminalPollResult{}, false, nil
	}
	now := time.Now()
	if entry.expired(now) {
		c.evict(key, entry)
		return TerminalPollResult{}, false, nil
	}
	entry.lastPoll = now
	// Deliver a fatal poll error once the reader has drained the cached bytes.
	if entry.err != nil && (!entry.synced || offset >= entry.endOffset()) {
		c.evict(key, entry)
		return TerminalPollResult{}, true, entry.err
	}
	c.startWorker(entry, poll)
	return entry.read(offset), true, nil
}

func (e *cachedTerminal) read(offset uint64) TerminalPollResult {
	if !e.synced {
		return TerminalPollResult{State: TerminalStarting, Offset: offset}
	}

	end := e.endOffset()
	result := TerminalPollResult{State: e.state, Offset: max(offset, end), More: e.more}
	if offset >= end {
		return result
	}
	start := max(offset, e.baseOffset)
	result.Offset = start + min(end-start, sandbox.TerminalPollChunkSize)
	result.Data = slices.Clone(e.buf[start-e.baseOffset : result.Offset-e.baseOffset])
	result.More = e.more || result.Offset < end || e.err != nil
	result.Truncated = offset < e.baseOffset || e.truncated && offset == e.baseOffset
	return result
}

func (c *terminalCache) registerPoll(key terminalKey, projectID string, offset, revision uint64, poll terminalPollFunc) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrTerminalUnavailable
	}
	if c.acceptsLookup(key, revision) {
		entry := c.findOrCreate(key, projectID, offset)
		entry.lastPoll = time.Now()
		c.startWorker(entry, poll)
	}
	return nil
}

func (c *terminalCache) recordStart(key terminalKey, projectID string, state TerminalState, revision uint64, poll terminalPollFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.acceptsLookup(key, revision) {
		return
	}
	entry := c.findOrCreate(key, projectID, 0)
	if !entry.synced {
		entry.state = state
	}
	c.startWorker(entry, poll)
}

func (c *terminalCache) acceptsLookup(key terminalKey, revision uint64) bool {
	return !c.closed && c.revisions[key.owner].generation == revision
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

func (c *terminalCache) close(ctx context.Context) error {
	c.mu.Lock()
	c.closed = true
	for key, entry := range c.entries {
		c.evict(key, entry)
	}
	workers := make([]chan struct{}, 0, len(c.workers))
	for done := range c.workers {
		workers = append(workers, done)
	}
	c.mu.Unlock()

	for _, done := range workers {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (c *terminalCache) recordInput(key terminalKey, projectID string, offset *uint64,
	result TerminalPollResult, revision uint64, poll terminalPollFunc,
) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.acceptsLookup(key, revision) {
		return
	}
	entry := c.entries[key]
	if entry != nil && entry.projectID != projectID {
		c.evict(key, entry)
		entry = nil
	}
	if offset != nil {
		entry = c.findOrCreate(key, projectID, *offset)
		if !entry.synced || result.Offset >= entry.endOffset() {
			entry.inputRevision++
			entry.err = nil
			entry.merge(result)
			if !entry.settledAt.IsZero() && entry.cancel != nil {
				entry.cancel()
			}
		}
	}
	if entry != nil {
		entry.lastPoll = time.Now()
		if entry.cancel == nil {
			c.startWorker(entry, poll)
		} else {
			entry.signal()
		}
	}
}

func (c *terminalCache) wakeWorker(key terminalKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry := c.entries[key]; entry != nil {
		entry.signal()
	}
}

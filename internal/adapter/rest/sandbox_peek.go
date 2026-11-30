package rest

import (
	"context"
	"errors"
	"net/http"
	"runtime/debug"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/OXeu/shinona/internal/auth"
)

const (
	maxSandboxPeeks      = 1024
	maxOwnerSandboxPeeks = 64
	sandboxPeekTTL       = 5 * time.Minute
	sandboxPeekResultTTL = time.Minute
	sandboxPeekYield     = 15 * time.Millisecond
)

var errPeekNotFound = codedError{errors.New("sandbox peek operation was not found"), "PEEK_NOT_FOUND"}

type peekPending struct {
	ID     string `json:"peekId"`
	Status string `json:"status"`
}

type peekResult struct {
	status int
	body   any
	err    error
}

func (result peekResult) deliver(c *gin.Context) {
	switch {
	case result.err != nil:
		writeError(c, result.err)
	case result.status == http.StatusNoContent:
		c.Status(result.status)
	default:
		c.JSON(result.status, result.body)
	}
}

// A work function either produces a final response or leaves a durable job
// for the client to drive via the peek route.
type peekWork func(context.Context, string) (peekResult, *durableWorkspacePeek)

type sandboxPeekStore struct {
	mu       sync.Mutex
	entries  map[string]*sandboxPeekEntry
	lifetime context.Context
}

// The store mutex protects all fields except the immutable owner and ready
// channel reference. Closing ready signals the end of background work.
type sandboxPeekEntry struct {
	owner   string
	expires time.Time
	ready   chan struct{}
	result  *peekResult
	job     *durableWorkspacePeek
	probing bool
}

func newSandboxPeekStore(lifetime context.Context) *sandboxPeekStore {
	if lifetime == nil {
		lifetime = context.Background()
	}
	return &sandboxPeekStore{entries: make(map[string]*sandboxPeekEntry), lifetime: lifetime}
}

func (s *sandboxPeekStore) prune(now time.Time) {
	for id, entry := range s.entries {
		if !now.Before(entry.expires) {
			delete(s.entries, id)
		}
	}
}

func (s *sandboxPeekStore) insert(owner string) (string, *sandboxPeekEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.prune(now)
	if len(s.entries) >= maxSandboxPeeks {
		return "", nil
	}
	count := 0
	for _, entry := range s.entries {
		if entry.owner == owner {
			count++
		}
	}
	if count >= maxOwnerSandboxPeeks {
		return "", nil
	}
	id := uuid.NewString()
	entry := &sandboxPeekEntry{owner: owner, expires: now.Add(sandboxPeekTTL), ready: make(chan struct{})}
	s.entries[id] = entry
	return id, entry
}

func (s *sandboxPeekStore) finishWork(id string, entry *sandboxPeekEntry, result peekResult, job *durableWorkspacePeek) {
	defer close(entry.ready)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if s.entries[id] != entry || !now.Before(entry.expires) {
		return
	}
	entry.job = job
	if job == nil {
		entry.result = &result
		entry.expires = now.Add(sandboxPeekResultTTL)
	}
}

type sandboxPeekLookup struct {
	entry  *sandboxPeekEntry
	ready  <-chan struct{}
	result *peekResult
	job    *durableWorkspacePeek
}

// lookup consumes a finished response or reserves a single durable probe.
func (s *sandboxPeekStore) lookup(id, owner string) sandboxPeekLookup {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(time.Now())
	entry := s.entries[id]
	if entry == nil || entry.owner != owner {
		return sandboxPeekLookup{}
	}
	found := sandboxPeekLookup{entry: entry}
	switch {
	case entry.result != nil:
		found.result = entry.result
		delete(s.entries, id)
	case entry.job == nil:
		found.ready = entry.ready
	case !entry.probing:
		entry.probing = true
		found.job = entry.job
	}
	return found
}

func (s *sandboxPeekStore) finishProbe(id string, entry *sandboxPeekEntry, complete bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries[id] != entry {
		return false
	}
	if !time.Now().Before(entry.expires) {
		delete(s.entries, id)
		return false
	}
	if complete {
		delete(s.entries, id)
	}
	entry.probing = false
	return true
}

func peekRoute[Input any](r *handler, body bool, prepare func(context.Context, Input) (peekWork, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		var args Input
		if !bind(c, &args, body) {
			return
		}
		work, err := prepare(c.Request.Context(), args)
		if err != nil {
			writeError(c, err)
			return
		}
		r.startSandboxPeek(c, work)
	}
}

func peekOutput[Output any](status int, operation func(context.Context) (Output, error)) peekWork {
	return func(ctx context.Context, _ string) (peekResult, *durableWorkspacePeek) {
		body, err := operation(ctx)
		return peekResult{status: status, body: body, err: err}, nil
	}
}

func peekAction(operation func(context.Context) error) peekWork {
	return peekOutput(http.StatusNoContent, func(ctx context.Context) (any, error) {
		return nil, operation(ctx)
	})
}

func peekCommand[Input any](r *handler, body bool, operation func(context.Context, Input) error) gin.HandlerFunc {
	return peekRoute(r, body, func(_ context.Context, args Input) (peekWork, error) {
		return peekAction(func(ctx context.Context) error { return operation(ctx, args) }), nil
	})
}

func (r *handler) startSandboxPeek(c *gin.Context, work peekWork) {
	c.Header("Cache-Control", "private, no-store")
	user := auth.CurrentUser(c.Request.Context())
	id, entry := r.sandboxPeeks.insert(user.ID)
	if entry == nil {
		reject(c, http.StatusTooManyRequests, "SANDBOX_PEEK_LIMIT", "Too many pending sandbox operations.")
		return
	}
	ctx := auth.WithUser(r.sandboxPeeks.lifetime, user)
	go r.runSandboxPeek(ctx, id, entry, work)
	writePeekPending(c, id)
}

func (r *handler) runSandboxPeek(ctx context.Context, id string, entry *sandboxPeekEntry, work peekWork) {
	var result peekResult
	var job *durableWorkspacePeek
	defer func() {
		if recovered := recover(); recovered != nil {
			r.logger.Error("sandbox peek operation panicked", "error", recovered, "stack", string(debug.Stack()))
			result.err = errors.New("the run service is unavailable")
		}
		r.sandboxPeeks.finishWork(id, entry, result, job)
	}()
	result, job = work(ctx, id)
}

func (r *handler) PeekSandbox(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	ctx := c.Request.Context()
	id, owner := c.Param("peekId"), auth.CurrentUser(ctx).ID
	found := r.sandboxPeeks.lookup(id, owner)
	if found.ready != nil {
		timer := time.NewTimer(sandboxPeekYield)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			writePeekPending(c, id)
			return
		case <-timer.C:
		case <-found.ready:
		}
		found = r.sandboxPeeks.lookup(id, owner)
	}
	switch {
	case found.entry == nil:
		writeError(c, errPeekNotFound)
	case found.result != nil:
		found.result.deliver(c)
	case found.job != nil:
		r.peekWorkspaceJob(c, id, found)
	default:
		writePeekPending(c, id)
	}
}

func writePeekPending(c *gin.Context, id string) {
	c.JSON(http.StatusAccepted, peekPending{ID: id, Status: "pending"})
}

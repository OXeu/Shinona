package rest

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"runtime/debug"
	"sync"
	"time"
	"uuid"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/auth"
)

const (
	maxSandboxPeeks      = 1024
	maxOwnerSandboxPeeks = 64
	sandboxPeekTTL       = 5 * time.Minute
	sandboxPeekResultTTL = time.Minute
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

type peekWork func(context.Context) peekResult

type peekState int

const (
	peekMissing peekState = iota
	peekPendingState
	peekDone
)

type sandboxPeekStore struct {
	mu       sync.Mutex
	entries  map[string]*sandboxPeekEntry
	lifetime context.Context
}

type sandboxPeekEntry struct {
	owner   string
	expires time.Time
	result  *peekResult
}

func newSandboxPeekStore(lifetime context.Context) *sandboxPeekStore {
	if lifetime == nil {
		lifetime = context.Background()
	}
	return &sandboxPeekStore{entries: make(map[string]*sandboxPeekEntry), lifetime: lifetime}
}

func (s *sandboxPeekStore) prune(now time.Time) {
	maps.DeleteFunc(s.entries, func(_ string, entry *sandboxPeekEntry) bool {
		return !now.Before(entry.expires)
	})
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
	id := uuid.New().String()
	entry := &sandboxPeekEntry{owner: owner, expires: now.Add(sandboxPeekTTL)}
	s.entries[id] = entry
	return id, entry
}

func (s *sandboxPeekStore) finishWork(id string, entry *sandboxPeekEntry, result peekResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if s.entries[id] != entry || !now.Before(entry.expires) {
		return
	}
	entry.result = &result
	entry.expires = now.Add(sandboxPeekResultTTL)
}

func (s *sandboxPeekStore) peek(id, owner string) (peekResult, peekState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(time.Now())
	entry := s.entries[id]
	if entry == nil || entry.owner != owner {
		return peekResult{}, peekMissing
	}
	if entry.result == nil {
		return peekResult{}, peekPendingState
	}
	delete(s.entries, id)
	return *entry.result, peekDone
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
	return func(ctx context.Context) peekResult {
		body, err := operation(ctx)
		return peekResult{status: status, body: body, err: err}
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
	defer func() {
		if recovered := recover(); recovered != nil {
			r.logger.Error("sandbox peek operation panicked", "error", recovered, "stack", string(debug.Stack()))
			result.err = errors.New("the run service is unavailable")
		}
		r.sandboxPeeks.finishWork(id, entry, result)
	}()
	result = work(ctx)
}

func (r *handler) PeekSandbox(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	id, owner := c.Param("peekId"), auth.CurrentUser(c.Request.Context()).ID
	result, state := r.sandboxPeeks.peek(id, owner)
	switch state {
	case peekMissing:
		writeError(c, errPeekNotFound)
	case peekPendingState:
		writePeekPending(c, id)
	case peekDone:
		result.deliver(c)
	}
}

func writePeekPending(c *gin.Context, id string) {
	c.JSON(http.StatusAccepted, peekPending{ID: id, Status: "pending"})
}

package run

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/OXeu/shinona/internal/keylock"
	"github.com/OXeu/shinona/internal/sandbox"
)

type sessionKey struct {
	owner string
	id    string
}

type LiveProgress struct {
	TurnID   string
	Revision string
	Parts    []TurnPart
	Steering []SteeringMessage
	Context  ContextUsage
}

// Controls routes commands to the active turn of each session.
type Controls struct {
	mu           sync.Mutex
	claiming     chan struct{}
	leases       keylock.Locks[sandbox.ProjectKey]
	active       map[sessionKey]*activeTurn
	liveProjects map[sandbox.ProjectKey][]*liveWorkspace
	wakeOnce     sync.Once
	wake         chan struct{}
	instanceOnce sync.Once
	instanceID   string
}

type activeTurn struct {
	item          Run
	ctx           context.Context
	cancel        context.CancelFunc
	steering      Steering
	parts         []TurnPart
	finalized     int
	usage         ContextUsage
	revision      uint64
	stopping      bool
	finishing     bool
	workspace     *liveWorkspace
	progressWrite sync.Mutex
}

func (c *Controls) instance() string {
	c.instanceOnce.Do(func() {
		var raw [8]byte
		_, _ = rand.Read(raw[:])
		c.instanceID = hex.EncodeToString(raw[:])
	})
	return c.instanceID
}

func (a *activeTurn) revisionToken(instance string) string {
	if a == nil {
		return ""
	}
	return fmt.Sprintf("%s:%s:%d", instance, a.item.ID, a.revision)
}

func (a *activeTurn) progress(instance string) LiveProgress {
	if a == nil {
		return LiveProgress{}
	}
	return LiveProgress{
		TurnID:   a.item.ID,
		Revision: a.revisionToken(instance),
		Parts:    slices.Clone(a.parts),
		Context:  a.usage,
	}
}

func (a *activeTurn) matches(owner, session, id string) bool {
	return a != nil && a.item.ID == id && a.item.OwnerID == owner && a.item.SessionID == session
}

func (a *activeTurn) key() sessionKey {
	return sessionKey{owner: a.item.OwnerID, id: a.item.SessionID}
}

func (c *Controls) wakeQueue() {
	select {
	case c.queueWake() <- struct{}{}:
	default:
	}
}

func (c *Controls) queueWake() chan struct{} {
	c.wakeOnce.Do(func() { c.wake = make(chan struct{}, 1) })
	return c.wake
}

func (c *Controls) claim(ctx context.Context, repo turnClaimer) (*activeTurn, error) {
	if err := c.beginClaim(ctx); err != nil {
		return nil, err
	}
	defer c.endClaim()
	item, err := repo.ClaimNext(ctx, time.Now().UTC())
	if err != nil || item == nil {
		return nil, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	return c.register(*item, runCtx, cancel), nil
}

func (c *Controls) register(item Run, ctx context.Context, cancel context.CancelFunc) *activeTurn {
	parts := item.Parts
	if item.Checkpoint != nil {
		parts = item.Checkpoint.Parts
	}
	active := &activeTurn{item: item, ctx: ctx, cancel: cancel, revision: 1, parts: slices.Clone(parts), usage: item.LiveContext}
	key := active.key()
	active.steering.onDelivery = func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.active[key] == active {
			active.revision++
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active == nil {
		c.active = make(map[sessionKey]*activeTurn)
	}
	c.active[key] = active
	return active
}

func (c *Controls) unregister(active *activeTurn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active[active.key()] == active {
		delete(c.active, active.key())
	}
}

func (c *Controls) beginClaim(ctx context.Context) error {
	for ctx.Err() == nil {
		c.mu.Lock()
		claiming := c.claiming
		if claiming == nil {
			c.claiming = make(chan struct{})
			c.mu.Unlock()
			return nil
		}
		c.mu.Unlock()
		select {
		case <-claiming:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return ctx.Err()
}

func (c *Controls) endClaim() {
	c.mu.Lock()
	defer c.mu.Unlock()
	close(c.claiming)
	c.claiming = nil
}

func (c *Controls) updateSteering(owner, session, id string, change func(*Steering) error) error {
	c.mu.Lock()
	key := sessionKey{owner: owner, id: session}
	active := c.active[key]
	available := active.matches(owner, session, id) && !active.stopping && !active.finishing && active.ctx.Err() == nil
	c.mu.Unlock()
	if !available {
		return ErrNotRunning
	}
	if err := change(&active.steering); err != nil {
		return err
	}
	c.mu.Lock()
	if c.active[key] == active {
		active.revision++
	}
	c.mu.Unlock()
	return nil
}

func (c *Controls) stop(ctx context.Context, repo queuedTurnStopper, owner, session, id string) error {
	key := sessionKey{owner: owner, id: session}
	if c.cancelActive(key, id) {
		return nil
	}
	err := repo.StopQueued(ctx, owner, session, id, time.Now().UTC())
	switch {
	case err == nil:
		c.wakeQueue()
		return nil
	case !errors.Is(err, ErrTurnClaimed):
		return err
	}

	// The durable status can become RUNNING before the worker registers it.
	c.mu.Lock()
	active, claiming := c.active[key], c.claiming
	c.mu.Unlock()
	if !active.matches(owner, session, id) && claiming != nil {
		select {
		case <-claiming:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.cancelActive(key, id) {
		return nil
	}
	return ErrNotRunning
}

func (c *Controls) cancelActive(key sessionKey, id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	active := c.active[key]
	if !active.matches(key.owner, key.id, id) {
		return false
	}
	return active.stop()
}

func (a *activeTurn) stop() bool {
	if a.finishing {
		return false
	}
	a.stopping = true
	a.cancel()
	return true
}

func (c *Controls) beginCompletion(active *activeTurn) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	active.finishing = true
	return active.stopping
}

func (c *Controls) stopAccount(owner string) {
	c.mu.Lock()
	for key, active := range c.active {
		if key.owner == owner {
			if !active.finishing {
				active.stopping = true
			}
			active.cancel()
		}
	}
	c.mu.Unlock()
}

func (c *Controls) runningTurn(key sessionKey) (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	active := c.active[key]
	if active == nil {
		return "", ""
	}
	return active.item.ID, active.revisionToken(c.instance())
}

func (c *Controls) progress(key sessionKey, turnID string) LiveProgress {
	c.mu.Lock()
	active := c.active[key]
	if turnID != "" && !active.matches(key.owner, key.id, turnID) {
		c.mu.Unlock()
		return LiveProgress{}
	}
	progress := active.progress(c.instance())
	c.mu.Unlock()
	if active != nil {
		progress.Steering = active.steering.snapshot()
	}
	return progress
}

func (c *Controls) addProgress(turn *Run) string {
	progress := c.progress(sessionKey{turn.OwnerID, turn.SessionID}, turn.ID)
	if progress.TurnID != turn.ID {
		return ""
	}
	turn.Steering = progress.Steering
	turn.Parts = progress.Parts
	turn.LiveContext = progress.Context
	return progress.Revision
}

func (c *Controls) reportParts(active *activeTurn, offset int, parts []TurnPart) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := active.key()
	if c.active[key] != active || offset < active.finalized || offset > len(active.parts) ||
		slices.Equal(active.parts[offset:], parts) {
		return false
	}
	clear(active.parts[offset:])
	active.parts = append(active.parts[:offset], parts...)
	active.revision++
	return true
}

func (c *Controls) finalizeParts(active *activeTurn, count int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := active.key()
	if c.active[key] == active && count > active.finalized && count <= len(active.parts) {
		active.finalized = count
	}
}

func (c *Controls) reportContext(active *activeTurn, usage ContextUsage) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active[active.key()] != active || active.usage == usage {
		return false
	}
	active.usage = usage
	active.revision++
	return true
}

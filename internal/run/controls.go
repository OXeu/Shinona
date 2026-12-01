package run

import (
	"context"
	"sync"

	"github.com/OXeu/shinona/internal/keylock"
	"github.com/OXeu/shinona/internal/sandbox"
)

type sessionKey struct {
	owner string
	id    string
}

// Controls routes commands to the active turn of each session.
type Controls struct {
	mu           sync.Mutex
	leases       keylock.Locks[sandbox.ProjectKey]
	active       map[sessionKey]*activeTurn
	liveProjects map[sandbox.ProjectKey][]*liveWorkspace
}

type activeTurn struct {
	item      Run
	ctx       context.Context
	cancel    context.CancelFunc
	stopping  bool
	finishing bool
	workspace *liveWorkspace
}

func (a *activeTurn) matches(owner, session, id string) bool {
	return a != nil && a.item.ID == id && a.item.OwnerID == owner && a.item.SessionID == session
}

func (a *activeTurn) key() sessionKey {
	return sessionKey{owner: a.item.OwnerID, id: a.item.SessionID}
}

func (c *Controls) register(item Run, ctx context.Context, cancel context.CancelFunc) *activeTurn {
	active := &activeTurn{item: item, ctx: ctx, cancel: cancel}
	key := active.key()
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

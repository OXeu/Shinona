package rest

import (
	"context"
	"sync"
	"unsafe"

	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/responsecache"
)

const (
	sessionListHistoryLimit = 256
	sessionListMaxSnapshot  = 64 << 10
)

type sessionListScope struct {
	owner, project string
	filtered       bool
}

type sessionListKey struct {
	sessionListScope
	etag string
}

type sessionListVersion struct {
	key      sessionListKey
	revision int64
	body     sessionsResponse
	encoded  []byte
	zstd     func() []byte
}

func (v sessionListVersion) retainedBytes() int {
	size := int(unsafe.Sizeof(v)) + cap(v.encoded) + len(v.key.owner) + len(v.key.project) + len(v.key.etag)
	if len(v.encoded) >= httpserver.MinimumCompressSize {
		// Reserve space for compression, which runs only when requested.
		size += len(v.encoded)
	}
	size += cap(v.body.Projects) * int(unsafe.Sizeof(projectResponse{}))
	for _, project := range v.body.Projects {
		size += len(project.ID) + len(project.Name)
	}
	size += cap(v.body.Sessions) * int(unsafe.Sizeof(sessionSummary{}))
	for _, session := range v.body.Sessions {
		size += len(session.ID) + len(session.Title)
		if session.ProjectID != nil {
			size += int(unsafe.Sizeof(*session.ProjectID)) + len(*session.ProjectID)
		}
	}
	return size
}

func (v sessionListVersion) cacheWeight(budget int) (int, bool) {
	if len(v.encoded) > min(budget, sessionListMaxSnapshot) {
		return 0, false
	}
	size := v.retainedBytes()
	return size, size <= budget
}

// Recent versions allow any tab to resume from its own snapshot. Missing
// versions, including after restart or eviction, use a full response.
type sessionListHistory struct {
	mu       sync.Mutex
	versions responsecache.Store[sessionListKey, sessionListVersion]
	latest   map[sessionListScope]sessionListKey
	loading  map[sessionListRevision]*sessionListLoad
}

type sessionListRevision struct {
	scope    sessionListScope
	revision int64
}

type sessionListLoad struct {
	done    chan struct{}
	version sessionListVersion
	err     error
	retry   bool
}

func (h *sessionListHistory) get(key sessionListKey) (sessionsResponse, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	version, found := h.versions.Get(key)
	return version.body, found
}

func (h *sessionListHistory) currentLocked(scope sessionListScope, revision int64) (sessionListVersion, bool) {
	if key, ok := h.latest[scope]; ok {
		if version, cached := h.versions.Peek(key); cached && version.revision == revision {
			return h.versions.Get(key)
		}
	}
	return sessionListVersion{}, false
}

func (h *sessionListHistory) load(
	ctx context.Context, key sessionListRevision, build func() (sessionListVersion, error),
) (sessionListVersion, error) {
	for {
		if err := ctx.Err(); err != nil {
			return sessionListVersion{}, err
		}
		h.mu.Lock()
		if version, found := h.currentLocked(key.scope, key.revision); found {
			h.mu.Unlock()
			return version, nil
		}
		load := h.loading[key]
		if load == nil {
			load = &sessionListLoad{done: make(chan struct{})}
			if h.loading == nil {
				h.loading = make(map[sessionListRevision]*sessionListLoad)
			}
			h.loading[key] = load
			h.mu.Unlock()
			return h.buildLoad(ctx, key, load, build)
		}
		h.mu.Unlock()
		select {
		case <-ctx.Done():
			return sessionListVersion{}, ctx.Err()
		case <-load.done:
		}
		if err := ctx.Err(); err != nil {
			return sessionListVersion{}, err
		}
		if !load.retry {
			return load.version, load.err
		}
	}
}

func (h *sessionListHistory) buildLoad(
	ctx context.Context, key sessionListRevision, load *sessionListLoad, build func() (sessionListVersion, error),
) (sessionListVersion, error) {
	// Build on the request goroutine so HTTP recovery catches a panic.
	// A canceled leader must not fail other callers.
	finished := false
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		load.retry = !finished || (load.err != nil && ctx.Err() != nil)
		delete(h.loading, key)
		if len(h.loading) == 0 {
			h.loading = nil
		}
		close(load.done)
	}()
	load.version, load.err = build()
	finished = true
	return load.version, load.err
}

func (h *sessionListHistory) save(version sessionListVersion, size int) sessionListVersion {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := version.key
	revision := version.revision
	if cached, ok := h.versions.Peek(key); ok {
		cached.revision = max(cached.revision, revision)
		version = cached
		size = cached.retainedBytes()
	}
	h.versions.Put(key, version, size, func(evicted sessionListKey) {
		if scope := evicted.sessionListScope; h.latest[scope] == evicted {
			delete(h.latest, scope)
		}
	})
	scope := key.sessionListScope
	latest, exists := h.versions.Peek(h.latest[scope])
	if !exists || latest.revision <= revision {
		h.latest[scope] = key
	}
	return version
}

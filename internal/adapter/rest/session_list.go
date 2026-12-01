package rest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/responsecache"
)

func (r *handler) buildSessionList(
	ctx context.Context, history *sessionListHistory, scope sessionListScope, cacheBytes int,
) (sessionListVersion, error) {
	var projectID *string
	if scope.filtered {
		projectID = &scope.project
	}
	snapshot, err := r.service.SessionListSnapshot(ctx, scope.owner, projectID)
	if err != nil {
		return sessionListVersion{}, r.apiError(err)
	}
	current := publicSessionList(snapshot)
	body, err := json.Marshal(current)
	if err != nil {
		return sessionListVersion{}, r.apiError(err)
	}
	hash := sha256.New()
	_, _ = fmt.Fprintf(hash, "%q/%t/%q\n", scope.owner, scope.filtered, scope.project)
	_, _ = hash.Write(body)
	// The same snapshot can be transported with different content encodings.
	tag := `W/"` + hex.EncodeToString(hash.Sum(nil)) + `"`
	version := sessionListVersion{key: sessionListKey{scope, tag}, revision: snapshot.Revision, body: current, encoded: body}
	if size, ok := version.cacheWeight(cacheBytes); ok {
		// The project value may refer to the full request query string.
		version.key.project = strings.Clone(scope.project)
		if len(body) >= httpserver.MinimumCompressSize {
			version.zstd = sync.OnceValue(func() []byte { return httpserver.EncodeZstdForCache(body) })
		}
		version = history.save(version, size)
	}
	return version, nil
}

func (r *handler) sessionList(cacheBytes int) gin.HandlerFunc {
	history := sessionListHistory{
		versions: responsecache.NewStore[sessionListKey, sessionListVersion](sessionListHistoryLimit, cacheBytes),
		latest:   make(map[sessionListScope]sessionListKey),
	}
	return func(c *gin.Context) {
		zstd := httpserver.NegotiateZstd(c.Writer, c.Request)
		var args struct {
			ProjectID *string `form:"projectId"`
			Delta     bool    `form:"delta"`
		}
		if !bind(c, &args, false) {
			return
		}
		ctx := c.Request.Context()
		scope := sessionListScope{owner: auth.CurrentUser(ctx).ID}
		// A tab can retain an old account after another tab changes the cookie.
		// Keep the response out of that account's shared browser snapshot.
		if expected := c.GetHeader("X-Shinona-Account"); expected != "" && expected != scope.owner {
			reject(c, http.StatusUnauthorized, "AUTH_REQUIRED", "Sign in required.")
			return
		}
		if args.ProjectID != nil {
			scope.filtered, scope.project = true, *args.ProjectID
		}
		revision, err := r.service.SessionListRevision(ctx, scope.owner)
		if err != nil {
			writeError(c, r.apiError(err))
			return
		}
		key := sessionListRevision{scope: scope, revision: revision}
		version, err := history.load(ctx, key, func() (sessionListVersion, error) {
			return r.buildSessionList(ctx, &history, scope, cacheBytes)
		})
		if err != nil {
			if ctx.Err() == nil {
				writeError(c, err)
			}
			return
		}
		r.respondSessionList(c, version, &history, args.Delta, zstd)
	}
}

func (r *handler) respondSessionList(c *gin.Context, version sessionListVersion, history *sessionListHistory, delta, zstd bool) {
	tag := version.key.etag
	c.Header("ETag", tag)
	c.Header("Cache-Control", "private, no-store")
	validators := c.Request.Header.Values("If-None-Match")
	if sessionListUnchanged(validators, tag) {
		c.Status(http.StatusNotModified)
		return
	}
	// Only a single validator identifies a base for a patch.
	body, cachedZstd := version.encoded, version.zstd
	if delta && len(validators) == 1 {
		patch, err := history.sessionListPatch(version, validators[0])
		if err != nil {
			writeError(c, r.apiError(err))
			return
		}
		if patch != nil {
			body, cachedZstd = patch, nil
		}
	}
	r.writeSessionList(c, body, cachedZstd, zstd)
}

func (h *sessionListHistory) sessionListPatch(version sessionListVersion, validator string) ([]byte, error) {
	baseTag := `W/` + strings.TrimPrefix(strings.TrimSpace(validator), `W/`)
	base, found := h.get(sessionListKey{version.key.sessionListScope, baseTag})
	if !found {
		return nil, nil
	}
	patch, err := json.Marshal(diffSessions(base, version.body))
	if err != nil {
		return nil, err
	}
	if len(patch) >= len(version.encoded) {
		return nil, nil
	}
	return patch, nil
}

func (r *handler) writeSessionList(c *gin.Context, body []byte, cachedZstd func() []byte, zstd bool) {
	const contentType = "application/json; charset=utf-8"
	if !zstd || len(body) < httpserver.MinimumCompressSize {
		c.Data(http.StatusOK, contentType, body)
		return
	}
	if cachedZstd != nil {
		if compressed := cachedZstd(); compressed != nil {
			c.Header("Content-Encoding", httpserver.ZstdEncoding)
			c.Data(http.StatusOK, contentType, compressed)
			return
		}
	}
	c.Header("Content-Type", contentType)
	writer, finish := httpserver.NewZstdResponse(c.Writer, c.Writer)
	_, err := writer.Write(body)
	if err = errors.Join(err, finish(err == nil)); err != nil {
		r.logger.Debug("write session list response", "error", err)
	}
}

func sessionListUnchanged(validators []string, tag string) bool {
	tag = strings.TrimPrefix(tag, "W/")
	for _, line := range validators {
		if strings.TrimSpace(line) == "*" {
			return true
		}
		for value := strings.TrimLeft(line, " \t,"); value != ""; value = strings.TrimLeft(value, " \t,") {
			opaque, ok := strings.CutPrefix(strings.TrimPrefix(value, "W/"), `"`)
			if !ok {
				break
			}
			opaque, value, ok = strings.Cut(opaque, `"`)
			value = strings.TrimLeft(value, " \t")
			if !ok || (value != "" && value[0] != ',') {
				break
			}
			if `"`+opaque+`"` == tag {
				return true
			}
		}
	}
	return false
}

type listPatch[T any] struct {
	Upsert []T       `json:"upsert,omitempty"`
	Order  *[]string `json:"order,omitempty"`
}

type sessionsPatch struct {
	Delta struct {
		Projects *listPatch[projectResponse] `json:"projects,omitempty"`
		Sessions *listPatch[sessionSummary]  `json:"sessions,omitempty"`
	} `json:"delta"`
}

func diffSessions(base, current sessionsResponse) (patch sessionsPatch) {
	patch.Delta.Projects = diffList(base.Projects, current.Projects, func(item projectResponse) string { return item.ID },
		func(a, b projectResponse) bool { return a == b })
	patch.Delta.Sessions = diffList(base.Sessions, current.Sessions, func(item sessionSummary) string { return item.ID }, sameSessionSummary)
	return patch
}

func sameSessionSummary(a, b sessionSummary) bool {
	if (a.ProjectID == nil) != (b.ProjectID == nil) || (a.ProjectID != nil && *a.ProjectID != *b.ProjectID) {
		return false
	}
	a.ProjectID, b.ProjectID = nil, nil
	return a == b
}

// When membership or ordering changes, Order gives the new sequence of IDs.
// IDs omitted from Order have left the list. Upsert contains only changed rows.
func diffList[T any](base, current []T, id func(T) string, equal func(T, T) bool) *listPatch[T] {
	previous := make(map[string]T, len(base))
	order := make([]string, len(base))
	for i, item := range base {
		key := id(item)
		previous[key], order[i] = item, key
	}
	patch := listPatch[T]{}
	next := make([]string, len(current))
	for i, item := range current {
		key := id(item)
		next[i] = key
		if prior, ok := previous[key]; !ok || !equal(prior, item) {
			patch.Upsert = append(patch.Upsert, item)
		}
	}
	if !slices.Equal(order, next) {
		patch.Order = &next
	}
	if patch.Order == nil && len(patch.Upsert) == 0 {
		return nil
	}
	return &patch
}

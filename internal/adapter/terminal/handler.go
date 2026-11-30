// Package terminal connects authenticated browsers to retained sandbox PTYs.
package terminal

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/timing"
)

const Path = "/api/terminal/v1"

const (
	requestTimeout    = 5 * time.Second
	heartbeat         = 15 * time.Second
	maxInputBodyBytes = 32 << 10
)

type Source interface {
	Terminals(context.Context, string, string) ([]run.TerminalTab, error)
	StartTerminal(context.Context, context.Context, string, string) (run.TerminalTab, error)
	Terminal(context.Context, string, string, string) (*run.TerminalSession, error)
	StopTerminal(context.Context, string, string, string) error
}

type handler struct {
	lifetime    context.Context
	source      Source
	sessionUser func(*http.Request) (*auth.User, error)
	logger      *slog.Logger
}

func Routes(mux httpserver.Routes, lifetime context.Context, source Source,
	requireUser, sameOriginJSON func(http.Handler) http.Handler,
	sessionUser func(*http.Request) (*auth.User, error), logger *slog.Logger,
) {
	h := handler{lifetime: lifetime, source: source, sessionUser: sessionUser, logger: logger}
	mux.Handle("GET "+Path, requireUser(http.HandlerFunc(h.list)))
	mux.Handle("GET "+Path+"/stream", requireUser(http.HandlerFunc(h.stream)))
	mux.Handle("POST "+Path+"/create", sameOriginJSON(requireUser(http.HandlerFunc(h.create))))
	mux.Handle("POST "+Path+"/close", sameOriginJSON(requireUser(http.HandlerFunc(h.close))))
	mux.Handle("POST "+Path+"/input", sameOriginJSON(requireUser(http.HandlerFunc(h.input))))
	mux.Handle("POST "+Path+"/resize", sameOriginJSON(requireUser(http.HandlerFunc(h.resize))))
}

func (h handler) list(w http.ResponseWriter, r *http.Request) {
	session := r.URL.Query().Get("session")
	if !validID(session) {
		httpserver.WriteError(w, http.StatusBadRequest, "INVALID_TERMINAL_REQUEST", "Invalid conversation.")
		return
	}
	list := timing.Start(r.Context(), "terminal_list")
	tabs, err := h.source.Terminals(r.Context(), auth.CurrentUser(r.Context()).ID, session)
	list()
	if err != nil {
		h.respondError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, tabs)
}

type terminalRequest struct {
	Session  string `json:"session"`
	Terminal string `json:"terminal"`
}

func readRequest(w http.ResponseWriter, r *http.Request, needsTerminal bool) (terminalRequest, bool) {
	var request terminalRequest
	if err := httpserver.DecodeJSON(w, r, 1024, &request); err != nil ||
		!validID(request.Session) || (needsTerminal && !validID(request.Terminal)) {
		httpserver.WriteError(w, http.StatusBadRequest, "INVALID_TERMINAL_REQUEST", "Invalid terminal request.")
		return terminalRequest{}, false
	}
	return request, true
}

func validID(id string) bool { return id != "" && len(id) <= 128 }

func (h handler) create(w http.ResponseWriter, r *http.Request) {
	request, ok := readRequest(w, r, false)
	if !ok {
		return
	}
	start := timing.Start(r.Context(), "terminal_register")
	tab, err := h.source.StartTerminal(r.Context(), h.lifetime, auth.CurrentUser(r.Context()).ID, request.Session)
	start()
	if err != nil {
		h.respondError(w, err)
		return
	}
	h.writeJSON(w, http.StatusCreated, tab)
}

func (h handler) close(w http.ResponseWriter, r *http.Request) {
	request, ok := readRequest(w, r, true)
	if !ok {
		return
	}
	stop := timing.Start(r.Context(), "terminal_close")
	err := h.source.StopTerminal(r.Context(), auth.CurrentUser(r.Context()).ID, request.Session, request.Terminal)
	stop()
	if err != nil && !errors.Is(err, run.ErrTerminalNotFound) {
		h.respondError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type inputRequest struct {
	Session  string `json:"session"`
	Terminal string `json:"terminal"`
	Data     string `json:"data"`
}

func (h handler) input(w http.ResponseWriter, r *http.Request) {
	var request inputRequest
	if err := httpserver.DecodeJSON(w, r, maxInputBodyBytes, &request); err != nil ||
		!validID(request.Session) || !validID(request.Terminal) || request.Data == "" {
		httpserver.WriteError(w, http.StatusBadRequest, "INVALID_TERMINAL_REQUEST", "Invalid terminal input.")
		return
	}
	raw, err := base64.StdEncoding.DecodeString(request.Data)
	if err != nil || len(raw) == 0 || len(raw) > sandbox.TerminalChunkSize {
		httpserver.WriteError(w, http.StatusBadRequest, "INVALID_TERMINAL_REQUEST", "Invalid terminal input.")
		return
	}
	h.performAction(w, r, request.Session, request.Terminal, "pty_input", func(ctx context.Context, tab *run.TerminalSession) error {
		return tab.Input(ctx, raw)
	})
}

type resizeRequest struct {
	Session  string `json:"session"`
	Terminal string `json:"terminal"`
	Cols     uint32 `json:"cols"`
	Rows     uint32 `json:"rows"`
}

func (h handler) resize(w http.ResponseWriter, r *http.Request) {
	var request resizeRequest
	if err := httpserver.DecodeJSON(w, r, 1024, &request); err != nil ||
		!validID(request.Session) || !validID(request.Terminal) {
		httpserver.WriteError(w, http.StatusBadRequest, "INVALID_TERMINAL_REQUEST", "Invalid terminal resize.")
		return
	}
	size := sandbox.TerminalSize{Cols: request.Cols, Rows: request.Rows}
	if !size.Valid() {
		httpserver.WriteError(w, http.StatusBadRequest, "INVALID_TERMINAL_REQUEST", "Invalid terminal resize.")
		return
	}
	h.performAction(w, r, request.Session, request.Terminal, "pty_resize", func(ctx context.Context, tab *run.TerminalSession) error {
		return tab.Resize(ctx, size)
	})
}

func (h handler) performAction(w http.ResponseWriter, r *http.Request, session, id, phase string,
	action func(context.Context, *run.TerminalSession) error,
) {
	lookup := timing.Start(r.Context(), "terminal_lookup")
	tab, err := h.source.Terminal(r.Context(), auth.CurrentUser(r.Context()).ID, session, id)
	lookup()
	if err != nil {
		h.respondError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	stop := context.AfterFunc(h.lifetime, cancel)
	defer stop()
	runPhase := timing.Start(ctx, phase)
	err = action(ctx, tab)
	runPhase()
	if err != nil {
		h.respondError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h handler) writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		h.logger.Debug("write terminal response", "error", err)
	}
}

func (h handler) respondError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, run.ErrSession), errors.Is(err, run.ErrTerminalNotFound):
		httpserver.WriteError(w, http.StatusNotFound, "TERMINAL_NOT_FOUND", "Terminal conversation or tab not found.")
	case errors.Is(err, run.ErrTerminalLimit):
		httpserver.WriteError(w, http.StatusConflict, "TERMINAL_LIMIT", "Terminal limit reached.")
	case errors.Is(err, run.ErrWorkspaceBusy):
		httpserver.WriteError(w, http.StatusConflict, "WORKSPACE_BUSY", "Workspace is busy.")
	case errors.Is(err, run.ErrTerminalUnavailable):
		httpserver.WriteError(w, http.StatusServiceUnavailable, "TERMINAL_UNAVAILABLE", "Terminal unavailable.")
	default:
		h.logger.Warn("terminal request", "error", err)
		httpserver.WriteError(w, http.StatusInternalServerError, "TERMINAL_UNAVAILABLE", "Terminal unavailable.")
	}
}

func (h handler) stream(w http.ResponseWriter, r *http.Request) {
	owner := auth.CurrentUser(r.Context()).ID
	session, id := r.URL.Query().Get("session"), r.URL.Query().Get("terminal")
	if !validID(session) || !validID(id) {
		httpserver.WriteError(w, http.StatusBadRequest, "INVALID_TERMINAL_REQUEST", "Invalid terminal request.")
		return
	}
	lookup := timing.Start(r.Context(), "terminal_lookup")
	tab, err := h.source.Terminal(r.Context(), owner, session, id)
	lookup()
	if err != nil {
		h.respondError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")

	rc := http.NewResponseController(w)
	if err := setStreamWriteDeadline(rc, time.Now().Add(requestTimeout)); err != nil {
		return
	}
	w.WriteHeader(http.StatusOK)
	if err := rc.Flush(); err != nil {
		return
	}
	if err := setStreamWriteDeadline(rc, time.Time{}); err != nil {
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(h.lifetime, cancel)
	defer stop()
	request := r.Clone(ctx)
	_ = streamSession(ctx, w, rc, tab, h.logger, heartbeat, func(check context.Context) (bool, error) {
		user, err := h.sessionUser(request.WithContext(check))
		return user != nil && user.ID == owner, err
	})
}

func streamSession(ctx context.Context, w io.Writer, rc *http.ResponseController, tab *run.TerminalSession,
	logger *slog.Logger, interval time.Duration, authorized func(context.Context) (bool, error),
) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	cursor := streamCursor{w: w, rc: rc, tab: tab, replayEnd: tab.ReplayEnd()}
	var output [sandbox.TerminalChunkSize]byte
	for ctx.Err() == nil {
		if pollTick(ticker.C) && !revalidateStream(ctx, w, rc, logger, authorized) {
			return nil
		}
		changed, done, err := cursor.step(output[:])
		if err != nil || done {
			return err
		}
		if changed == nil {
			continue
		}
		ticked, ok := awaitStreamUpdate(ctx, changed, ticker.C)
		if !ok {
			return ctx.Err()
		}
		if ticked && !revalidateStream(ctx, w, rc, logger, authorized) {
			return nil
		}
	}
	return ctx.Err()
}

type streamCursor struct {
	w                 io.Writer
	rc                *http.ResponseController
	tab               *run.TerminalSession
	offset, replayEnd uint64
	reported          run.TerminalState
}

func (c *streamCursor) step(output []byte) (<-chan struct{}, bool, error) {
	var boundary *uint64
	if c.offset < c.replayEnd {
		boundary = &c.replayEnd
	}
	next, n, state, changed := c.tab.Output(c.offset, output, boundary)
	c.offset = next
	if boundary != nil && n == 0 && c.offset >= c.replayEnd {
		return nil, false, nil
	}
	exiting := state == run.TerminalExited || state == run.TerminalFailed
	if shouldAnnounceState(state, c.reported, boundary != nil, exiting, n) {
		if err := writeStateEvent(c.w, c.rc, state); err != nil {
			return nil, false, err
		}
		c.reported = state
	}
	if n > 0 {
		encoded := base64.StdEncoding.EncodeToString(output[:n])
		if err := writeSSE(c.w, c.rc, "event: output\ndata: "+encoded+"\n\n"); err != nil {
			return nil, false, err
		}
		return nil, false, nil
	}
	return changed, exiting, nil
}

func pollTick(ticks <-chan time.Time) bool {
	select {
	case <-ticks:
		return true
	default:
		return false
	}
}

// Announce running after the replay boundary even under continuous
// output. Announce exit only after delivering the final output.
func shouldAnnounceState(state, reported run.TerminalState, replaying, exiting bool, n int) bool {
	if state == reported {
		return false
	}
	if exiting || replaying {
		return n == 0
	}
	return true
}

func awaitStreamUpdate(ctx context.Context, changed <-chan struct{}, ticks <-chan time.Time) (ticked, ok bool) {
	select {
	case <-ctx.Done():
		return false, false
	case <-changed:
		return false, true
	case <-ticks:
		return true, true
	}
}

func revalidateStream(ctx context.Context, w io.Writer, rc *http.ResponseController, logger *slog.Logger,
	authorized func(context.Context) (bool, error),
) bool {
	check, stop := context.WithTimeout(ctx, requestTimeout)
	ok, err := authorized(check)
	stop()
	if ctx.Err() != nil {
		return false
	}
	if err != nil {
		logger.Warn("verify terminal session", "error", err)
		_ = writeSSE(w, rc, "event: error\ndata: {}\n\n")
		return false
	}
	if !ok {
		_ = writeSSE(w, rc, "event: unauthorized\ndata: {}\n\n")
		return false
	}
	return writeSSE(w, rc, ": ping\n\n") == nil
}

func writeStateEvent(w io.Writer, rc *http.ResponseController, state run.TerminalState) error {
	payload, err := json.Marshal(map[string]run.TerminalState{"state": state})
	if err != nil {
		return err
	}
	return writeSSE(w, rc, "event: state\ndata: "+string(payload)+"\n\n")
}

func writeSSE(w io.Writer, rc *http.ResponseController, frame string) error {
	if err := setStreamWriteDeadline(rc, time.Now().Add(requestTimeout)); err != nil {
		return err
	}
	if _, err := io.WriteString(w, frame); err != nil {
		return err
	}
	if err := rc.Flush(); err != nil {
		return err
	}
	return setStreamWriteDeadline(rc, time.Time{})
}

func setStreamWriteDeadline(rc *http.ResponseController, deadline time.Time) error {
	err := rc.SetWriteDeadline(deadline)
	if errors.Is(err, http.ErrNotSupported) {
		return nil
	}
	return err
}

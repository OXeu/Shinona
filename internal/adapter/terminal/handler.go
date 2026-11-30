// Package terminal connects authenticated browsers to retained sandbox PTYs.
package terminal

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/timing"
)

const Path = "/api/terminal/v1"

const (
	requestTimeout    = 10 * time.Second
	maxInputBodyBytes = 32 << 10
)

var terminalIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

type Source interface {
	Terminals(ctx context.Context, owner, session string) ([]run.TerminalTab, error)
	StartTerminal(ctx context.Context, owner, session string, size sandbox.TerminalSize) (run.TerminalTab, error)
	PollTerminal(ctx context.Context, owner, session, terminal string, offset uint64) (run.TerminalPollResult, error)
	TerminalInput(ctx context.Context, owner, session, terminal string, data []byte, offset *uint64) (run.TerminalPollResult, error)
	ResizeTerminal(ctx context.Context, owner, session, terminal string, size sandbox.TerminalSize) error
	StopTerminal(ctx context.Context, owner, session, terminal string) error
}

type handler struct {
	source Source
	logger *slog.Logger
}

func Routes(mux httpserver.Routes, source Source,
	requireUser, sameOriginJSON func(http.Handler) http.Handler, logger *slog.Logger,
) {
	h := handler{source: source, logger: logger}
	mux.Handle("GET "+Path, requireUser(http.HandlerFunc(h.list)))
	mux.Handle("GET "+Path+"/poll", requireUser(http.HandlerFunc(h.poll)))
	mux.Handle("POST "+Path+"/create", requireUser(sameOriginJSON(http.HandlerFunc(h.create))))
	mux.Handle("POST "+Path+"/close", requireUser(sameOriginJSON(http.HandlerFunc(h.close))))
	mux.Handle("POST "+Path+"/input", requireUser(sameOriginJSON(http.HandlerFunc(h.input))))
	mux.Handle("POST "+Path+"/resize", requireUser(sameOriginJSON(http.HandlerFunc(h.resize))))
}

func (h handler) list(w http.ResponseWriter, r *http.Request) {
	session := r.URL.Query().Get("session")
	if !validID(session) {
		invalidRequest(w, "Invalid conversation.")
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

func (h handler) poll(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	session, terminal := query.Get("session"), query.Get("terminal")
	if err != nil || !validID(session) || !validID(terminal) {
		invalidRequest(w, "Invalid terminal request.")
		return
	}
	var offset uint64
	if query.Has("offset") {
		offset, err = strconv.ParseUint(query.Get("offset"), 10, 64)
		if err != nil {
			invalidRequest(w, "Invalid terminal offset.")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	finish := timing.Start(ctx, "terminal_poll")
	result, err := h.source.PollTerminal(ctx, auth.CurrentUser(ctx).ID, session, terminal, offset)
	finish()
	if err != nil {
		h.respondError(w, err)
		return
	}
	h.writePoll(w, result)
}

type terminalRequest struct {
	Session  string `json:"session"`
	Terminal string `json:"terminal"`
}

func (r terminalRequest) valid() bool {
	return validID(r.Session) && validID(r.Terminal)
}

func validID(id string) bool {
	return id != "." && id != ".." && terminalIDPattern.MatchString(id)
}

type createRequest struct {
	Session string `json:"session"`
	sandbox.TerminalSize
}

func (h handler) create(w http.ResponseWriter, r *http.Request) {
	var request createRequest
	if err := httpserver.DecodeJSON(w, r, 1024, &request); err != nil || !validID(request.Session) {
		invalidRequest(w, "Invalid terminal request.")
		return
	}
	size, valid := request.DefaultOrValid()
	if !valid {
		invalidRequest(w, "Invalid terminal size.")
		return
	}
	start := timing.Start(r.Context(), "terminal_register")
	tab, err := h.source.StartTerminal(r.Context(), auth.CurrentUser(r.Context()).ID, request.Session, size)
	start()
	if err != nil {
		h.respondError(w, err)
		return
	}
	h.writeJSON(w, http.StatusCreated, tab)
}

func (h handler) close(w http.ResponseWriter, r *http.Request) {
	var request terminalRequest
	if err := httpserver.DecodeJSON(w, r, 1024, &request); err != nil || !request.valid() {
		invalidRequest(w, "Invalid terminal request.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	stop := timing.Start(ctx, "terminal_close")
	err := h.source.StopTerminal(ctx, auth.CurrentUser(ctx).ID, request.Session, request.Terminal)
	stop()
	if err != nil && !errors.Is(err, run.ErrTerminalNotFound) {
		h.respondError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type inputRequest struct {
	terminalRequest
	Data   string  `json:"data"`
	Offset *uint64 `json:"offset"`
}

func (h handler) input(w http.ResponseWriter, r *http.Request) {
	var request inputRequest
	if err := httpserver.DecodeJSON(w, r, maxInputBodyBytes, &request); err != nil || !request.valid() {
		invalidRequest(w, "Invalid terminal input.")
		return
	}
	raw, err := base64.StdEncoding.DecodeString(request.Data)
	if err != nil || len(raw) == 0 || len(raw) > sandbox.TerminalChunkSize {
		invalidRequest(w, "Invalid terminal input.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	finish := timing.Start(ctx, "pty_input")
	result, err := h.source.TerminalInput(ctx, auth.CurrentUser(ctx).ID, request.Session, request.Terminal, raw, request.Offset)
	finish()
	if err != nil {
		h.respondError(w, err)
		return
	}
	if request.Offset != nil {
		h.writePoll(w, result)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type resizeRequest struct {
	terminalRequest
	sandbox.TerminalSize
}

func (h handler) resize(w http.ResponseWriter, r *http.Request) {
	var request resizeRequest
	if err := httpserver.DecodeJSON(w, r, 1024, &request); err != nil || !request.valid() || !request.Valid() {
		invalidRequest(w, "Invalid terminal resize.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	finish := timing.Start(ctx, "pty_resize")
	err := h.source.ResizeTerminal(ctx, auth.CurrentUser(ctx).ID, request.Session, request.Terminal, request.TerminalSize)
	finish()
	if err != nil {
		h.respondError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type pollResponse struct {
	State     run.TerminalState `json:"state"`
	Offset    uint64            `json:"offset"`
	Data      string            `json:"data,omitempty"`
	More      bool              `json:"more,omitempty"`
	Truncated bool              `json:"truncated,omitempty"`
}

func (h handler) writePoll(w http.ResponseWriter, result run.TerminalPollResult) {
	w.Header().Set("Cache-Control", "no-store")
	h.writeJSON(w, http.StatusOK, pollResponse{
		State: result.State, Offset: result.Offset, Data: base64.StdEncoding.EncodeToString(result.Data),
		More: result.More, Truncated: result.Truncated,
	})
}

func (h handler) writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		h.logger.Debug("write terminal response", "error", err)
	}
}

func invalidRequest(w http.ResponseWriter, message string) {
	httpserver.WriteError(w, http.StatusBadRequest, "INVALID_TERMINAL_REQUEST", message)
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

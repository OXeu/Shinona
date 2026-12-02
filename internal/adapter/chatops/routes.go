package chatops

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/pinagent"
)

const (
	hookPath         = "/api/chatops/hooks/"
	MaxBodyBytes     = 256 << 10
	admissionTimeout = 2500 * time.Millisecond
)

// Routes registers the public, token-authenticated IM callback.
func (s *Service) Routes(router *gin.Engine) {
	router.POST(hookPath+":token", s.callback)
}

func (s *Service) callback(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), admissionTimeout)
	defer cancel()
	c.Header("Cache-Control", "no-store")

	writer := httpserver.UnwrapResponseWriter(c.Writer)
	body, err := io.ReadAll(http.MaxBytesReader(writer, c.Request.Body, MaxBodyBytes))
	if err != nil {
		s.rejectBody(c, err)
		return
	}
	ch, err := s.Channels.GetChatOpsChannelByTokenHash(ctx, pinagent.HashToken(c.Param("token")))
	if err != nil {
		s.rejectCallback(c, err)
		return
	}
	if !ch.Enabled || ch.TransportMode != webhook {
		c.Status(http.StatusOK)
		return
	}

	event, err := parseCallback(ch, c.Request.Header, body, s.now())
	if err != nil {
		s.rejectCallback(c, err)
		return
	}
	if event.challenge != nil {
		c.JSON(http.StatusOK, gin.H{"challenge": *event.challenge})
		return
	}
	if err := s.handleInbound(ctx, ch, event.message); err != nil {
		s.rejectCallback(c, err)
		return
	}
	c.Status(http.StatusOK)
}

func (s *Service) rejectBody(c *gin.Context, err error) {
	if _, oversized := errors.AsType[*http.MaxBytesError](err); oversized {
		httpserver.WriteError(c.Writer, http.StatusRequestEntityTooLarge, "CHATOPS_PAYLOAD_TOO_LARGE", "ChatOps payload is too large")
		return
	}
	httpserver.WriteError(c.Writer, http.StatusBadRequest, "CHATOPS_INVALID_PAYLOAD", "could not read ChatOps payload")
}

func (s *Service) rejectCallback(c *gin.Context, err error) {
	switch {
	case errors.Is(err, pinagent.ErrNotFound):
		httpserver.WriteError(c.Writer, http.StatusNotFound, "CHATOPS_NOT_FOUND", "ChatOps channel not found")
	case errors.Is(err, pinagent.ErrUnauthorized):
		httpserver.WriteError(c.Writer, http.StatusUnauthorized, "CHATOPS_UNAUTHORIZED", "invalid ChatOps credentials")
	case errors.Is(err, pinagent.ErrInvalid):
		httpserver.WriteError(c.Writer, http.StatusBadRequest, "CHATOPS_INVALID_PAYLOAD", "invalid ChatOps payload")
	default:
		s.logger().WarnContext(c.Request.Context(), "process ChatOps callback", "error", err)
		httpserver.WriteError(c.Writer, http.StatusInternalServerError, "CHATOPS_UNAVAILABLE", "ChatOps service is unavailable")
	}
}

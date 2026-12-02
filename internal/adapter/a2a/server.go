package a2a

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

const requestBodyLimit = 2 << 20

func (s *Service) Routes(router gin.IRoutes) {
	router.GET(agentPath+":id"+cardPath, s.authenticate(func(c *gin.Context, agent pinagent.Agent) {
		c.JSON(http.StatusOK, BuildAgentCard(s.origin(), agent))
	}))
	router.POST(agentPath+":id"+rpcPath, s.authenticate(s.serveRPC))
}

func (s *Service) authenticate(handler func(*gin.Context, pinagent.Agent)) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		fields := strings.Fields(c.GetHeader("Authorization"))
		if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
			rejectBearer(c)
			return
		}
		lookup := s.AgentLookup
		if lookup == nil {
			lookup, _ = s.Agents.(AgentByTokenLookup)
		}
		if lookup == nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "A2A authentication is unavailable"})
			return
		}
		id := c.Param("id")
		agent, err := lookup.GetPinAgentByA2ATokenHash(c.Request.Context(), id, pinagent.HashToken(fields[1]))
		if err != nil {
			if errors.Is(err, pinagent.ErrNotFound) || errors.Is(err, pinagent.ErrUnauthorized) {
				rejectBearer(c)
			} else {
				s.logger().Error("A2A token lookup failed", "agentID", id, "error", err)
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "A2A authentication failed"})
			}
			return
		}
		if agent.ID != id || agent.OwnerID == "" || !pinagent.MatchToken(fields[1], agent.A2ATokenHash) {
			rejectBearer(c)
			return
		}
		if !agent.HasPlugin(run.PluginA2A) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "A2A is disabled for this agent"})
			return
		}
		handler(c, agent)
	}
}

func rejectBearer(c *gin.Context) {
	c.Header("WWW-Authenticate", "Bearer")
	c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "A valid A2A bearer token is required"})
}

func (s *Service) serveRPC(c *gin.Context, agent pinagent.Agent) {
	if content := c.ContentType(); content != "" && content != "application/json" {
		writeRPCError(c, nil, -32005, "A2A requests require application/json")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, requestBodyLimit))
	if err != nil {
		if _, oversized := errors.AsType[*http.MaxBytesError](err); oversized {
			writeRPCError(c, nil, invalidRPC, "A2A request exceeds the body limit")
			return
		}
		writeRPCError(c, nil, invalidJSON, "Could not read the JSON payload")
		return
	}
	if !json.Valid(body) {
		writeRPCError(c, nil, invalidJSON, "Invalid JSON payload")
		return
	}
	var req rpcRequest
	if json.Unmarshal(body, &req) != nil || req.JSONRPC != rpcVersion || req.Method == "" || !validRPCID(req.ID) {
		writeRPCError(c, nil, invalidRPC, "Invalid request")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), s.timeout())
	defer cancel()
	stop := context.AfterFunc(s.lifetime(), cancel)
	defer stop()
	result, fault := s.dispatchRPC(ctx, agent, req)
	if len(req.ID) == 0 {
		c.Status(http.StatusNoContent)
		return
	}
	if fault != nil {
		writeRPCError(c, req.ID, fault.Code, fault.Message)
		return
	}
	c.JSON(http.StatusOK, gin.H{"jsonrpc": rpcVersion, "id": req.ID, "result": result})
}

func validRPCID(id json.RawMessage) bool {
	if len(id) == 0 {
		return true // JSON-RPC notification.
	}
	return id[0] == '"' || id[0] == '-' || (id[0] >= '0' && id[0] <= '9') || string(id) == "null"
}

func writeRPCError(c *gin.Context, id json.RawMessage, code int, message string) {
	c.JSON(http.StatusOK, gin.H{"jsonrpc": rpcVersion, "id": id, "error": rpcError{Code: code, Message: message}})
}

func (s *Service) dispatchRPC(ctx context.Context, agent pinagent.Agent, req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "SendMessage", "message/send":
		old := req.Method == "message/send"
		var params sendParams
		if json.Unmarshal(req.Params, &params) != nil {
			return nil, &rpcError{Code: invalidParam, Message: "Invalid message parameters"}
		}
		task, err := s.receive(ctx, agent, params)
		if err != nil {
			return nil, s.rpcFault(err)
		}
		result := encodeTask(task, old)
		if old {
			return result, nil
		}
		return sendResult{Task: &result}, nil
	case "GetTask", "tasks/get", "CancelTask", "tasks/cancel":
		var params taskParams
		if json.Unmarshal(req.Params, &params) != nil || strings.TrimSpace(params.ID) == "" {
			return nil, &rpcError{Code: invalidParam, Message: "Task ID is required"}
		}
		var task pinagent.A2ATask
		var err error
		if req.Method == "CancelTask" || req.Method == "tasks/cancel" {
			task, err = s.cancelTask(ctx, agent, params.ID)
		} else {
			task, err = s.inboundTask(ctx, agent, params.ID)
		}
		if err != nil {
			return nil, s.rpcFault(err)
		}
		return encodeTask(task, strings.HasPrefix(req.Method, "tasks/")), nil
	default:
		return nil, &rpcError{Code: noSuchMethod, Message: "Method not found"}
	}
}

func (s *Service) rpcFault(err error) *rpcError {
	switch {
	case errors.Is(err, pinagent.ErrNotFound):
		return &rpcError{Code: taskNotFound, Message: "Task not found"}
	case errors.Is(err, run.ErrNotRunning):
		return &rpcError{Code: notCancelable, Message: "Task is not cancelable"}
	case errors.Is(err, pinagent.ErrLoopDetected):
		return &rpcError{Code: invalidParam, Message: pinagent.ErrLoopDetected.Error()}
	case errors.Is(err, pinagent.ErrInvalid):
		return &rpcError{Code: invalidParam, Message: "A nonempty text message is required"}
	default:
		s.logger().Error("A2A request failed", "error", err)
		return &rpcError{Code: internalRPC, Message: "Internal error"}
	}
}

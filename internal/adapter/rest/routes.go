package rest

import (
	"context"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"runtime"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/semaphore"

	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/adapter/preview"
	"github.com/OXeu/shinona/internal/responsecache"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/settings"
)

const Prefix = "/api/v1"

type Config struct {
	Lifetime              context.Context
	PinAgents             *PinAgentServices
	Preview               *preview.Service
	Transcript            TranscriptLimits
	SessionListCacheBytes int
}

type TranscriptLimits struct {
	Exports            int
	Pages              int
	ResponseCacheBytes int
	TurnCacheBytes     int
}

func DefaultConfig() Config {
	cpus := runtime.GOMAXPROCS(0)
	return Config{
		Transcript: TranscriptLimits{
			Exports:            min(max(cpus-1, 1), 4),
			Pages:              2 * min(max(cpus, 4), 16),
			ResponseCacheBytes: 16 << 20,
			TurnCacheBytes:     32 << 20,
		},
		SessionListCacheBytes: 16 << 20,
	}
}

// Register installs resource routes on the authenticated API group.
func Register(api *gin.RouterGroup, service *run.Service, services Settings, logger *slog.Logger, config Config) {
	limits := config.Transcript
	h := &handler{
		service: service, settings: services, logger: logger, pinAgents: config.PinAgents,
		preview:         config.Preview,
		sandboxPeeks:    newSandboxPeekStore(config.Lifetime),
		fullTranscript:  semaphore.NewWeighted(int64(limits.Exports)),
		pagedTranscript: semaphore.NewWeighted(int64(limits.Pages)),
		transcriptTurns: newEncodedTranscriptTurns(limits.TurnCacheBytes),
	}
	if limits.ResponseCacheBytes > 0 {
		h.transcriptPages = responsecache.New[transcriptPageKey, transcriptPageBody](256, limits.ResponseCacheBytes)
	}
	api.Use(protectWrites())
	api.GET("/sessions", h.sessionList(config.SessionListCacheBytes))
	api.GET("/sessions/:id/transcript", h.transcript)
	api.POST("/sessions/:id/transcript", h.syncTranscript)
	api.GET("/sessions/:id/workspace/raw", h.rawWorkspaceFile)
	api.GET("/sessions/:id/workspace/archive", h.archiveWorkspace)
	api.GET("/artifacts/:artifactId/download", h.downloadArtifact)

	// Session lists, transcripts, and file downloads write their own representations.
	api = api.Group("", httpserver.Compress)
	if h.pinAgents != nil {
		h.registerPinAgentRoutes(api)
		if h.pinAgents.ChatOps != nil {
			h.registerChatOpsRoutes(api.Group("/pin-agents/:id/chatops"))
		}
		if h.pinAgents.Notifications != nil {
			h.registerNotificationRoutes(api)
		}
	}
	api.GET("/mode", read(func(context.Context) (string, error) { return h.settings.Instance.Mode(), nil }))
	api.POST("/sessions", endpoint(http.StatusCreated, true, h.createSession))
	api.PATCH("/sessions/:id", endpoint(http.StatusOK, true, h.updateSession))
	api.DELETE("/sessions/:id", command(false, h.archiveSession))
	api.PUT("/sessions/:id/read-marker", command(true, h.markSessionRead))
	api.POST("/sessions/:id/turns", endpoint(http.StatusAccepted, true, h.SubmitRun))
	api.POST("/sessions/:id/turns/:turnId/retry", endpoint(http.StatusAccepted, true, h.RetryTurn))
	api.POST("/sessions/:id/turns/:turnId/revert", endpoint(http.StatusOK, true, h.RevertTurn))
	api.POST("/sessions/:id/turns/:turnId/steering", command(true, h.SteerRun))
	api.POST("/sessions/:id/turns/:turnId/steering/:steeringId/queue", command(true, h.queueSteering))
	api.DELETE("/sessions/:id/turns/:turnId/steering/:steeringId", endpoint(http.StatusOK, false, h.takeSteering))
	api.POST("/sessions/:id/turns/:turnId/steer", command(true, h.steerQueued))
	api.DELETE("/sessions/:id/turns/:turnId/queue", endpoint(http.StatusOK, false, h.takeQueued))
	api.POST("/sessions/:id/turns/:turnId/stop", command(false, h.StopRun))

	api.GET("/sessions/:id/workspace/root", endpoint(http.StatusOK, false, h.WorkspaceRoot))
	api.PUT("/sessions/:id/workspace/root", workspaceRoute(h, true, h.SetWorkspaceRoot))
	api.GET("/sessions/:id/workspace/changes", workspaceRoute(h, false, h.WorkspaceChanges))
	api.GET("/sessions/:id/workspace/history", workspaceRoute(h, false, h.WorkspaceHistory))
	api.GET("/sessions/:id/workspace/files", workspaceRoute(h, false, h.WorkspaceDirectory))
	api.GET("/sessions/:id/workspace/preview", workspaceRoute(h, false, h.WorkspacePreview))
	api.POST("/sessions/:id/workspace/commits", workspaceRoute(h, true, h.CommitWorkspace))
	api.PUT("/sessions/:id/workspace/file", endpoint(http.StatusOK, true, h.writeWorkspaceFile))
	api.POST("/sessions/:id/workspace/upload", h.uploadWorkspaceFiles)
	api.POST("/sessions/:id/workspace/mkdir", endpoint(http.StatusCreated, true, h.makeWorkspaceDirectory))
	api.DELETE("/sessions/:id/workspace/file", command(false, h.deleteWorkspaceFile))
	api.GET("/sessions/:id/artifacts", endpoint(http.StatusOK, false, h.sessionArtifacts))
	api.GET("/sessions/:id/preview/ports", endpoint(http.StatusOK, false, h.previewPorts))
	api.POST("/sessions/:id/preview/access", endpoint(http.StatusOK, true, h.issuePreviewAccess))
	api.GET("/artifacts/:artifactId", endpoint(http.StatusOK, false, h.artifact))
	api.GET("/sandbox/peek/:peekId", h.PeekSandbox)

	api.GET("/projects", read(h.Projects))
	api.POST("/projects", endpoint(http.StatusCreated, true, h.CreateProject))
	api.PATCH("/projects/:id", endpoint(http.StatusOK, true, h.RenameProject))
	api.DELETE("/projects/:id", peekCommand(h, false, h.RemoveProject))
	api.GET("/projects/:id/sandbox", peekRoute(h, false, h.ProjectSandbox))
	api.PUT("/projects/:id/sandbox/config", peekRoute(h, true, h.SaveProjectSandbox))
	api.POST("/projects/:id/sandbox", peekCommand(h, false, h.CreateProjectSandbox))
	api.DELETE("/projects/:id/sandbox", peekRoute(h, false, h.DestroyProjectSandbox))
	api.POST("/projects/:id/sandbox/recreate", peekRoute(h, false, h.RecreateProjectSandbox))
	api.GET("/snapshots", read(h.snapshots))
	api.POST("/projects/:id/snapshots", endpoint(http.StatusCreated, true, h.createSnapshot))
	api.POST("/projects/:id/snapshots/:snapshotId/apply", command(false, h.applySnapshot))
	api.DELETE("/snapshots/:snapshotId", command(false, h.deleteSnapshot))

	api.GET("/composer/options", read(h.ComposerOptions))
	api.PUT("/composer/defaults", endpoint(http.StatusOK, true, h.SetComposerDefaults))
	api.GET("/settings", read(h.settingsOverview))
	api.GET("/settings/application", read(func(ctx context.Context) ([]settings.Field, error) {
		return h.ApplicationSettings(ctx), nil
	}))
	api.PATCH("/settings/application", endpoint(http.StatusOK, true, h.UpdateApplicationSettings))
	api.GET("/settings/model", read(h.ModelSettings))
	api.PATCH("/settings/model", endpoint(http.StatusOK, true, h.UpdateModelSettings))
	api.POST("/settings/model/catalog", endpoint(http.StatusOK, true, h.FetchModels))
	api.GET("/settings/sandbox", read(h.SandboxSettings))
	api.PUT("/settings/sandbox/policy", endpoint(http.StatusOK, true, h.setSandboxPolicy))
	api.GET("/settings/mcp", read(h.MCPSettings))
	api.DELETE("/settings/mcp", read(h.ResetMCPSettings))
	api.PUT("/settings/mcp/servers", endpoint(http.StatusOK, true, h.SaveMCPServer))
	api.DELETE("/settings/mcp/servers", endpoint(http.StatusOK, false, h.RemoveMCPServer))
	api.GET("/settings/ssh", read(h.SSHServers))
	api.PUT("/settings/ssh/servers", endpoint(http.StatusOK, true, h.SaveSSHServer))
	api.POST("/settings/ssh/connection-test", peekCommand(h, true, h.TestSSHServer))
	api.DELETE("/settings/ssh/servers/:id", command(false, h.RemoveSSHServer))
}

func protectWrites() gin.HandlerFunc {
	protection := http.NewCrossOriginProtection()
	return func(c *gin.Context) {
		if err := protection.Check(c.Request); err != nil {
			reject(c, http.StatusForbidden, "CROSS_ORIGIN_REQUEST", "Cross-origin request is forbidden.")
			return
		}
		c.Next()
	}
}

func read[Output any](operation func(context.Context) (Output, error)) gin.HandlerFunc {
	return endpoint(http.StatusOK, false, func(ctx context.Context, _ struct{}) (Output, error) {
		return operation(ctx)
	})
}

func endpoint[Input, Output any](status int, body bool, operation func(context.Context, Input) (Output, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		var args Input
		if !bind(c, &args, body) {
			return
		}
		result, err := operation(c.Request.Context(), args)
		if err != nil {
			writeError(c, err)
			return
		}
		c.JSON(status, result)
	}
}

func command[Input any](body bool, operation func(context.Context, Input) error) gin.HandlerFunc {
	return func(c *gin.Context) {
		var args Input
		if !bind(c, &args, body) {
			return
		}
		if err := operation(c.Request.Context(), args); err != nil {
			writeError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func bind(c *gin.Context, args any, body bool) bool {
	if body {
		if !bindJSON(c, args) {
			return false
		}
	} else if c.Request.URL.RawQuery != "" && c.ShouldBindQuery(args) != nil {
		reject(c, http.StatusBadRequest, "INVALID_QUERY", "Invalid query parameters.")
		return false
	}
	if len(c.Params) != 0 && c.ShouldBindUri(args) != nil {
		reject(c, http.StatusBadRequest, "INVALID_RESOURCE_PATH", "Invalid resource path.")
		return false
	}
	return true
}

func bindJSON(c *gin.Context, args any) bool {
	contentType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || contentType != "application/json" {
		reject(c, http.StatusUnsupportedMediaType, "JSON_REQUIRED", "An application/json body is required.")
		return false
	}
	err = httpserver.DecodeJSON(c.Writer, c.Request, 6<<20, args)
	if err == nil {
		return true
	}
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		reject(c, http.StatusRequestEntityTooLarge, "REQUEST_TOO_LARGE", "Request body is too large.")
	} else {
		reject(c, http.StatusBadRequest, "INVALID_JSON", "Invalid JSON body.")
	}
	return false
}

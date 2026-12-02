package rest

import (
	"cmp"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/httpserver"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/settings"
	"github.com/OXeu/shinona/internal/workspace"
)

type codedError struct {
	error
	code string
}

type errorRule struct {
	cause  error
	code   string
	status int
}

var workspaceBusyRule = errorRule{run.ErrWorkspaceBusy, "WORKSPACE_BUSY", http.StatusConflict}

// Ordered to preserve precedence when an error matches more than one cause.
var apiErrors = []errorRule{
	{run.ErrInvalidPrompt, "INVALID_PROMPT", http.StatusBadRequest},
	{run.ErrImages, "INVALID_IMAGES", http.StatusBadRequest},
	{run.ErrTranscriptExportLimit, "TRANSCRIPT_EXPORT_LIMIT", http.StatusRequestEntityTooLarge},
	{run.ErrOptions, "INVALID_COMPOSER_OPTIONS", http.StatusBadRequest},
	{run.ErrNotRunning, "RUN_NOT_ACCEPTING", http.StatusConflict},
	{run.ErrQueueFull, "QUEUE_FULL", http.StatusConflict},
	{run.ErrInvalidTitle, "INVALID_SESSION_TITLE", http.StatusBadRequest},
	{run.ErrSession, "SESSION_NOT_FOUND", http.StatusNotFound},
	{run.ErrArtifactNotFound, "ARTIFACT_NOT_FOUND", http.StatusNotFound},
	{run.ErrArtifactExpired, "ARTIFACT_EXPIRED", http.StatusGone},
	{run.ErrArtifactInvalid, "ARTIFACT_INVALID", http.StatusBadRequest},
	{sandbox.ErrInvalidPort, "INVALID_PREVIEW_PORT", http.StatusBadRequest},
	{sandbox.ErrPreviewUnsupported, "PREVIEW_UNSUPPORTED", http.StatusBadRequest},
	{run.ErrSnapshotNotFound, "SNAPSHOT_NOT_FOUND", http.StatusNotFound},
	{run.ErrSnapshotInvalid, "SNAPSHOT_INVALID", http.StatusBadRequest},
	{run.ErrSnapshotQuota, "SNAPSHOT_QUOTA", http.StatusConflict},
	{run.ErrSnapshotUnsupported, "SNAPSHOT_UNSUPPORTED", http.StatusBadRequest},
	{run.ErrProjectName, "INVALID_PROJECT_NAME", http.StatusBadRequest},
	{run.ErrProjectExists, "PROJECT_NAME_EXISTS", http.StatusConflict},
	{run.ErrProject, "PROJECT_NOT_FOUND", http.StatusNotFound},
	{run.ErrProjectSandboxConfig, "INVALID_PROJECT_SANDBOX", http.StatusBadRequest},
	{run.ErrProjectSandboxCleanup, "PROJECT_SANDBOX_CLEANUP_FAILED", http.StatusBadGateway},
	{run.ErrProjectCleanupRequired, "PROJECT_SANDBOX_CLEANUP_REQUIRED", http.StatusConflict},
	{sandbox.ErrProjectChanged, "PROJECT_SANDBOX_CHANGED", http.StatusConflict},
	{run.ErrSandboxProvider, "SANDBOX_PROVIDER_UNAVAILABLE", http.StatusServiceUnavailable},
	{settings.ErrSSHServer, "SSH_SERVER_NOT_FOUND", http.StatusNotFound},
	{settings.ErrSSHServerName, "SSH_SERVER_NAME_EXISTS", http.StatusConflict},
	{settings.ErrSSHServerInUse, "SSH_SERVER_IN_USE", http.StatusConflict},
	workspaceBusyRule,
	{run.ErrActiveRun, "ACTIVE_TURN", http.StatusConflict},
	{run.ErrHistoryChanged, "HISTORY_CHANGED", http.StatusConflict},
	{run.ErrRetryTurn, "RETRY_TURN_UNAVAILABLE", http.StatusConflict},
	{run.ErrPolicy, "SANDBOX_POLICY_UNAVAILABLE", http.StatusBadRequest},
	{run.ErrModelConfig, "MISSING_MODEL_CONFIG", http.StatusBadRequest},
	{pinagent.ErrNotFound, "PIN_AGENT_NOT_FOUND", http.StatusNotFound},
	{pinagent.ErrInvalid, "PIN_AGENT_INVALID", http.StatusBadRequest},
	{pinagent.ErrConflict, "PIN_AGENT_CONFLICT", http.StatusConflict},
	{pinagent.ErrDisabled, "PIN_AGENT_DISABLED", http.StatusForbidden},
	{pinagent.ErrExpired, "WEBHOOK_EXPIRED", http.StatusGone},
	{pinagent.ErrUnauthorized, "PIN_AGENT_UNAUTHORIZED", http.StatusUnauthorized},
	{pinagent.ErrBusy, "PIN_AGENT_BUSY", http.StatusConflict},
	{pinagent.ErrLoopDetected, "A2A_LOOP_DETECTED", http.StatusBadRequest},
	{pinagent.ErrRemoteFailed, "A2A_REMOTE_FAILED", http.StatusBadGateway},
}

var workspaceErrors = []errorRule{
	{run.ErrWorkspaceUnavailable, "WORKSPACE_UNAVAILABLE", http.StatusServiceUnavailable},
	workspaceBusyRule,
	{workspace.ErrRepository, "WORKSPACE_NO_REPOSITORY", http.StatusBadRequest},
	{workspace.ErrPath, "WORKSPACE_INVALID_PATH", http.StatusBadRequest},
	{workspace.ErrTooLarge, "FILE_TOO_LARGE", http.StatusRequestEntityTooLarge},
	{workspace.ErrArchive, "INVALID_ARCHIVE", http.StatusBadRequest},
	{workspace.ErrBinary, "WORKSPACE_BINARY_FILE", http.StatusBadRequest},
	{workspace.ErrCommit, "WORKSPACE_COMMIT_FAILED", http.StatusBadRequest},
}

var errorStatuses = func() map[string]int {
	// Codes produced directly by handlers or by settings validation.
	statuses := map[string]int{
		"MCP_SERVER_NOT_FOUND":     http.StatusNotFound,
		errPeekNotFound.code:       http.StatusNotFound,
		"ADMIN_REQUIRED":           http.StatusForbidden,
		errWorkspaceSelection.code: http.StatusConflict,
		"MODEL_FETCH_FAILED":       http.StatusBadGateway,
		"OAUTH_DISCOVERY_FAILED":   http.StatusBadGateway,
		"SSH_CONNECTION_REFUSED":   http.StatusBadGateway,
		"SSH_HOST_UNREACHABLE":     http.StatusBadGateway,
		"SSH_CONNECTION_FAILED":    http.StatusBadGateway,
		"SSH_CONNECTION_TIMEOUT":   http.StatusGatewayTimeout,
		"SSH_DOCKER_TIMEOUT":       http.StatusGatewayTimeout,
	}
	for _, rules := range [][]errorRule{apiErrors, workspaceErrors} {
		for _, rule := range rules {
			statuses[rule.code] = rule.status
		}
	}
	return statuses
}()

func matchError(err error, rules []errorRule) (errorRule, bool) {
	for _, rule := range rules {
		if errors.Is(err, rule.cause) {
			return rule, true
		}
	}
	return errorRule{}, false
}

func (r *handler) apiError(err error) error {
	if err == nil {
		return nil
	}
	if rule, ok := matchError(err, apiErrors); ok {
		return codedError{err, rule.code}
	}
	r.logger.Error("REST request failed", "error", err)
	return errors.New("the run service is unavailable")
}

var errWorkspaceRoot = codedError{run.ErrWorkspaceRoot, "WORKSPACE_INVALID_ROOT"}

var errWorkspaceSelection = codedError{
	errors.New("the workspace selection changed, review the current changes"), "WORKSPACE_SELECTION_CHANGED",
}

// Workspace operations use the sentinel's public message, including for wrapped errors.
func (r *handler) workspaceError(err error) error {
	switch {
	case errors.Is(err, errWorkspaceRoot), errors.Is(err, run.ErrWorkspaceRoot):
		return errWorkspaceRoot
	case errors.Is(err, errWorkspaceSelection):
		return errWorkspaceSelection
	}
	if rule, ok := matchError(err, workspaceErrors); ok {
		return codedError{rule.cause, rule.code}
	}
	return r.apiError(err)
}

func settingsError(err error, fallback func(error) error) error {
	if err == nil {
		return nil
	}
	if invalid, ok := errors.AsType[*settings.ValidationError](err); ok {
		return codedError{err, invalid.Code}
	}
	return fallback(err)
}

func writeError(c *gin.Context, err error) {
	failure, ok := errors.AsType[codedError](err)
	if !ok {
		reject(c, http.StatusInternalServerError, "SERVICE_UNAVAILABLE", err.Error())
		return
	}
	status := cmp.Or(errorStatuses[failure.code], http.StatusBadRequest)
	if failure.code == errPeekNotFound.code {
		c.Header("X-Shinona-Error-Code", failure.code)
		c.Header("X-Content-Type-Options", "nosniff")
		c.AbortWithStatusJSON(status, gin.H{"message": "Sandbox peek operation was not found."})
		return
	}
	reject(c, status, failure.code, failure.Error())
}

func reject(c *gin.Context, status int, code, message string) {
	c.Abort()
	httpserver.WriteError(c.Writer, status, code, message)
}

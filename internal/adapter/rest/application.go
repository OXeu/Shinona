// Package rest exposes the signed-in application API over HTTP.
package rest

import (
	"context"
	"log/slog"

	"github.com/OXeu/shinona/internal/adapter/preview"
	"github.com/OXeu/shinona/internal/responsecache"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/settings"
	"golang.org/x/sync/semaphore"
)

type InstanceSettings interface {
	Mode() string
	Fields() []settings.Field
	Update(context.Context, []settings.Change) ([]settings.Field, error)
}

type ModelSettings interface {
	ModelFields(context.Context) ([]settings.Field, error)
	UpdateModelSettings(context.Context, []settings.Change) ([]settings.Field, error)
	ComposerOptions(context.Context) (ComposerOptions, error)
	FetchModels(context.Context, *string, *string) ([]ModelInfo, error)
}

type MCPSettings interface {
	MCPSettings(context.Context) (settings.MCPSettings, error)
	SaveMCPServer(context.Context, settings.MCPServerInput) (settings.MCPSettings, error)
	RemoveMCPServer(context.Context, string) (settings.MCPSettings, error)
	ResetMCPSettings(context.Context) (settings.MCPSettings, error)
}

type SSHSettings interface {
	SSHServers(context.Context) ([]settings.SSHServerInfo, error)
	SaveSSHServer(context.Context, settings.SSHServer) (settings.SSHServerInfo, error)
	TestSSHServer(context.Context, settings.SSHServer) error
	RemoveSSHServer(context.Context, string) error
}

// Settings supplies the services used by the settings and composer routes.
type Settings struct {
	Instance InstanceSettings
	Model    ModelSettings
	MCP      MCPSettings
	SSH      SSHSettings
}

type handler struct {
	service         *run.Service
	settings        Settings
	pinAgents       *PinAgentServices
	preview         *preview.Service
	logger          *slog.Logger
	sandboxPeeks    *sandboxPeekStore
	fullTranscript  *semaphore.Weighted
	pagedTranscript *semaphore.Weighted
	transcriptTurns encodedTranscriptTurns
	transcriptPages *responsecache.Cache[transcriptPageKey, transcriptPageBody]
}

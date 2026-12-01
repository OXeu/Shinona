package rest

import (
	"context"
	"fmt"

	"github.com/OXeu/shinona/internal/settings"
)

func (r *handler) MCPSettings(ctx context.Context) (settings.MCPSettings, error) {
	result, err := r.settings.MCP.MCPSettings(ctx)
	return result, r.mcpError("read", err)
}

func (r *handler) SaveMCPServer(ctx context.Context, input settings.MCPServerInput) (settings.MCPSettings, error) {
	result, err := r.settings.MCP.SaveMCPServer(ctx, input)
	return result, r.mcpError("save", err)
}

func (r *handler) RemoveMCPServer(ctx context.Context, args struct {
	Name string `form:"name"`
}) (settings.MCPSettings, error) {
	result, err := r.settings.MCP.RemoveMCPServer(ctx, args.Name)
	return result, r.mcpError("remove", err)
}

func (r *handler) ResetMCPSettings(ctx context.Context) (settings.MCPSettings, error) {
	result, err := r.settings.MCP.ResetMCPSettings(ctx)
	return result, r.mcpError("reset", err)
}

func (r *handler) mcpError(action string, err error) error {
	return settingsError(err, func(err error) error {
		r.logger.Error("MCP settings request failed", "operation", action, "error", err)
		return fmt.Errorf("could not %s MCP settings", action)
	})
}

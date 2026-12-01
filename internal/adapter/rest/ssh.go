package rest

import (
	"context"

	"github.com/OXeu/shinona/internal/settings"
)

func (r *handler) SSHServers(ctx context.Context) ([]settings.SSHServerInfo, error) {
	servers, err := r.settings.SSH.SSHServers(ctx)
	return nonNilSlice(servers), r.apiError(err)
}

type sshServerInput struct {
	settings.SSHServerInfo
	PrivateKey string `json:"privateKey"`
}

func (input sshServerInput) server() settings.SSHServer {
	return settings.SSHServer{SSHServerInfo: input.SSHServerInfo, PrivateKey: input.PrivateKey}
}

func (r *handler) SaveSSHServer(ctx context.Context, input sshServerInput) (settings.SSHServerInfo, error) {
	server, err := r.settings.SSH.SaveSSHServer(ctx, input.server())
	return server, settingsError(err, r.apiError)
}

func (r *handler) TestSSHServer(ctx context.Context, input sshServerInput) error {
	err := r.settings.SSH.TestSSHServer(ctx, input.server())
	return settingsError(err, r.apiError)
}

func (r *handler) RemoveSSHServer(ctx context.Context, args resourceID) error {
	err := r.settings.SSH.RemoveSSHServer(ctx, args.ID)
	return r.apiError(err)
}

package settings

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
)

const sshProviderPrefix = "ssh:"

func SSHProviderName(serverID string) string { return sshProviderPrefix + serverID }

func SSHProviderServerID(provider string) (string, bool) {
	return strings.CutPrefix(provider, sshProviderPrefix)
}

func CanonicalSSHAddress(raw string) (string, error) {
	host, port, err := net.SplitHostPort(strings.TrimSpace(raw))
	host = strings.TrimRight(host, ".")
	number, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || number < 1 || number > 65535 || host == "" ||
		strings.ContainsAny(host, " /?#@%\r\n\t") {
		return "", errors.New("SSH address must be a host and port")
	}
	return net.JoinHostPort(strings.ToLower(host), strconv.Itoa(number)), nil
}

var (
	ErrSSHServer      = errors.New("SSH server not found")
	ErrSSHServerInUse = errors.New("the SSH server is assigned to a project")
	ErrSSHServerName  = errors.New("an SSH server with this name already exists")
	ErrSSHKeyRequired = errors.New("enter a private key for the changed SSH address")
)

type SSHServerInfo struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Address         string `json:"address"`
	User            string `json:"user"`
	HostFingerprint string `json:"hostFingerprint"`
	Template        string `json:"template"`
}

type SSHServer struct {
	SSHServerInfo
	PrivateKey string `json:"-"`
}

type SSHRepository interface {
	SSHServers(context.Context, string) ([]SSHServerInfo, error)
	HasSSHServer(ctx context.Context, owner string) (bool, error)
	DefaultSSHServer(ctx context.Context, owner string) (SSHServer, error)
	SSHServer(ctx context.Context, owner, id string) (SSHServer, error)
	// Saves use a canonical address. A blank private key keeps the stored key
	// on updates to the same address. An address change requires a private key.
	SaveSSHServer(ctx context.Context, owner string, server SSHServer, create bool) error
	RemoveSSHServer(ctx context.Context, owner, id string) error
}

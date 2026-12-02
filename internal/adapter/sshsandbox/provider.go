// Package sshsandbox manages Docker-backed project workspaces on an SSH host.
package sshsandbox

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/OXeu/shinona/internal/sandbox"
)

var (
	ErrInvalidFingerprint = errors.New("SSH requires a SHA256 host key fingerprint")
	ErrInvalidPrivateKey  = errors.New("SSH requires a valid private key of at most 64 KiB")
	ErrEncryptedKey       = errors.New("the SSH private key is protected by a passphrase")
	ErrHostKeyMismatch    = errors.New("the SSH host key fingerprint does not match")
	ErrAuthentication     = errors.New("the SSH server did not accept public key authentication")
	ErrHandshake          = errors.New("the SSH handshake failed")
	ErrDockerUnavailable  = errors.New("the SSH user cannot access Docker")
)

type Config struct {
	Address         string
	User            string
	KeyPath         string
	HostFingerprint string
	Template        string
	PrivateKey      string
	DialContext     func(context.Context, string, string) (net.Conn, error)
	Container       ContainerConfig
	CleanupTimeout  time.Duration
	// Providers sharing ProjectConnections must use the same dial policy.
	ProjectConnections *ProjectConnections
}

type Provider struct {
	address   string
	client    *ssh.ClientConfig
	template  string
	dial      func(context.Context, string, string) (net.Conn, error)
	projects  *ProjectConnections
	identity  connectionIdentity
	container ContainerConfig
	cleanup   time.Duration
}

func projectHash(spec sandbox.Spec) [sha256.Size]byte {
	return sha256.Sum256([]byte(spec.OwnerID + "\x00" + spec.ProjectID))
}

func New(config Config) (*Provider, error) {
	host, port, err := net.SplitHostPort(config.Address)
	number, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || host == "" || number < 1 || number > 65535 {
		return nil, errors.New("SSH address must be a host and port")
	}
	if config.User == "" || config.Template == "" {
		return nil, errors.New("SSH requires a user and default Docker image")
	}
	container := config.Container
	if container == (ContainerConfig{}) {
		container = DefaultContainerConfig()
	}
	if err := container.Validate(); err != nil {
		return nil, err
	}
	if config.CleanupTimeout < 0 {
		return nil, errors.New("SSH cleanup timeout must be positive")
	}
	config.CleanupTimeout = cmp.Or(config.CleanupTimeout, sandbox.DefaultCleanupTimeout)
	fingerprint := config.HostFingerprint
	decoded, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(fingerprint, "SHA256:"))
	if err != nil || len(decoded) != sha256.Size || !strings.HasPrefix(fingerprint, "SHA256:") {
		return nil, ErrInvalidFingerprint
	}
	key, err := privateKey(config)
	if err != nil {
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		if _, encrypted := errors.AsType[*ssh.PassphraseMissingError](err); encrypted {
			return nil, ErrEncryptedKey
		}
		return nil, ErrInvalidPrivateKey
	}
	client := &ssh.ClientConfig{
		User: config.User, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if ssh.FingerprintSHA256(key) != fingerprint {
				return ErrHostKeyMismatch
			}
			return nil
		},
	}
	dial := config.DialContext
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	projects := config.ProjectConnections
	if projects == nil {
		projects = &ProjectConnections{}
	}
	identity := connectionIdentity{
		address: config.Address, user: config.User, hostFingerprint: fingerprint,
		keyFingerprint: ssh.FingerprintSHA256(signer.PublicKey()),
	}
	return &Provider{
		address: config.Address, client: client, template: config.Template, dial: dial,
		projects: projects, identity: identity, container: container, cleanup: config.CleanupTimeout,
	}, nil
}

func privateKey(config Config) ([]byte, error) {
	if config.KeyPath == "" {
		if config.PrivateKey == "" || len(config.PrivateKey) > sandbox.MaxFileBytes {
			return nil, ErrInvalidPrivateKey
		}
		return []byte(config.PrivateKey), nil
	}
	info, err := os.Stat(config.KeyPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > sandbox.MaxFileBytes {
		return nil, errors.New("SSH private key path must point to a readable key file")
	}
	file, err := os.Open(config.KeyPath)
	if err != nil {
		return nil, errors.New("SSH private key path must point to a readable key file")
	}
	defer func() { _ = file.Close() }()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > sandbox.MaxFileBytes {
		return nil, errors.New("SSH private key path must point to a readable key file")
	}
	key, err := io.ReadAll(io.LimitReader(file, sandbox.MaxFileBytes+1))
	if err != nil {
		return nil, errors.New("could not read the SSH private key file")
	}
	if len(key) > sandbox.MaxFileBytes {
		return nil, ErrInvalidPrivateKey
	}
	return key, nil
}

func (*Provider) Policies(string) []sandbox.Policy { return []sandbox.Policy{sandbox.Shared} }

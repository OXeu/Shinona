package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/OXeu/shinona/internal/adapter/sshsandbox"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
	"github.com/OXeu/shinona/internal/settings"
	"github.com/OXeu/shinona/internal/timing"
)

type pausedSSHMetadataWrite struct {
	settings.SSHRepository
	started chan struct{}
	resume  chan struct{}
}

func (repo *pausedSSHMetadataWrite) SaveSSHServer(ctx context.Context, owner string, server settings.SSHServer, create bool) error {
	if server.Name == "Metadata edit" {
		close(repo.started)
		<-repo.resume
	}
	return repo.SSHRepository.SaveSSHServer(ctx, owner, server, create)
}

func TestSSHMetadataEditDuringConcurrentKeyRotation(t *testing.T) {
	t.Run("same address keeps rotated key", func(t *testing.T) {
		testSSHMetadataEditDuringRotation(t, "")
	})
	t.Run("changed address rejects stale edit", func(t *testing.T) {
		testSSHMetadataEditDuringRotation(t, "new.example.test:2222")
	})
}

func testSSHMetadataEditDuringRotation(t *testing.T, newAddress string) {
	t.Helper()
	app, repo, _ := settingsTestApp(t, nil)
	ctx, cancel := context.WithTimeout(auth.WithUser(t.Context(), auth.User{ID: "alice"}), 3*time.Second)
	defer cancel()
	hostKey, oldKey := sshTestKey(t)
	_, newKey := sshTestKey(t)
	saved, err := app.SaveSSHServer(ctx, settings.SSHServer{
		SSHServerInfo: settings.SSHServerInfo{Name: "Original", Address: "test.example.com:22", User: "worker",
			HostFingerprint: ssh.FingerprintSHA256(hostKey.PublicKey())},
		PrivateKey: oldKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	paused := &pausedSSHMetadataWrite{SSHRepository: repo.Settings, started: make(chan struct{}), resume: make(chan struct{})}
	app.sshRuntime.repo = paused
	release := sync.OnceFunc(func() { close(paused.resume) })
	defer release()
	mutated := saved
	mutated.Name = "Metadata edit"
	metadataDone := make(chan error, 1)
	go func() {
		_, err := app.SaveSSHServer(ctx, settings.SSHServer{SSHServerInfo: mutated})
		metadataDone <- err
	}()
	select {
	case <-paused.started:
	case <-ctx.Done():
		t.Fatal("the metadata write did not reach persistence")
	}
	// Simulate a save from another runtime while the metadata write is paused.
	rotated := settings.SSHServer{SSHServerInfo: saved, PrivateKey: newKey}
	if newAddress != "" {
		rotated.Address = newAddress
	}
	if err := repo.Settings.SaveSSHServer(ctx, "alice", rotated, false); err != nil {
		t.Fatal(err)
	}
	release()
	var saveErr error
	select {
	case saveErr = <-metadataDone:
	case <-ctx.Done():
		t.Fatal("the metadata update did not finish")
	}
	wantName := mutated.Name
	if newAddress != "" {
		wantName = rotated.Name
		validation, ok := errors.AsType[*settings.ValidationError](saveErr)
		if !ok || validation.Code != "SSH_INVALID_PRIVATE_KEY" ||
			validation.Error() != "invalid settings: enter a private key for the changed SSH address" {
			t.Errorf("stale metadata edit returned %v, want the changed address private key validation error", saveErr)
		}
	} else if saveErr != nil {
		t.Error(saveErr)
	}
	server, err := repo.Settings.SSHServer(ctx, "alice", saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if server.Name != wantName || server.Address != rotated.Address || server.PrivateKey != strings.TrimSpace(newKey) {
		t.Errorf("stored server name = %q, address = %q, rotated key preserved = %t",
			server.Name, server.Address, server.PrivateKey == strings.TrimSpace(newKey))
	}
}

func TestSSHAddressChangeRequiresPrivateKey(t *testing.T) {
	// The draft address is allowed by the network policy so the key check is exercised independently.
	const newAddress = "127.0.0.1:1"
	hostKey, savedKey := sshTestKey(t)
	t.Setenv("SHINONA_TRUSTED_SSH_ADDRESSES", newAddress)

	app, repo, _ := settingsTestApp(t, nil)
	ctx, cancel := context.WithTimeout(auth.WithUser(t.Context(), auth.User{ID: "alice"}), 3*time.Second)
	defer cancel()
	saved, err := app.SaveSSHServer(ctx, settings.SSHServer{
		SSHServerInfo: settings.SSHServerInfo{Name: "Original", Address: "original.example.test:22", User: "worker",
			HostFingerprint: ssh.FingerprintSHA256(hostKey.PublicKey())},
		PrivateKey: savedKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	draft := settings.SSHServer{SSHServerInfo: saved}
	draft.Address = newAddress

	t.Run("test connection", func(t *testing.T) {
		err := app.TestSSHServer(ctx, draft)
		validation, ok := errors.AsType[*settings.ValidationError](err)
		if !ok || validation.Code != "SSH_INVALID_PRIVATE_KEY" {
			t.Fatalf("testing changed SSH address without a key returned %v, want private key validation before dialing", err)
		}
	})
	t.Run("save", func(t *testing.T) {
		_, saveErr := app.SaveSSHServer(ctx, draft)
		persisted, err := repo.Settings.SSHServer(ctx, "alice", saved.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !errors.Is(saveErr, settings.ErrInvalid) || persisted.Address != saved.Address || persisted.PrivateKey != savedKey {
			t.Fatalf("saving changed SSH address without a key: error = %v, saved address changed = %t, saved key changed = %t",
				saveErr, persisted.Address != saved.Address, persisted.PrivateKey != savedKey)
		}
	})
	t.Run("save same canonical address", func(t *testing.T) {
		draft.Address = "ORIGINAL.EXAMPLE.TEST.:022"
		updated, err := app.SaveSSHServer(ctx, draft)
		if err != nil || updated.Address != saved.Address {
			t.Fatalf("saving canonical equivalent without a key returned address %q, error %v", updated.Address, err)
		}
		persisted, err := repo.Settings.SSHServer(ctx, "alice", saved.ID)
		if err != nil || persisted.PrivateKey != savedKey {
			t.Fatalf("saving canonical equivalent did not keep the key: %v", err)
		}
	})
}

type pausedSSHLookup struct {
	settings.SSHRepository
	started chan struct{}
	resume  chan struct{}
	paused  atomic.Bool
}

func (repo *pausedSSHLookup) SSHServer(ctx context.Context, owner, id string) (settings.SSHServer, error) {
	server, err := repo.SSHRepository.SSHServer(ctx, owner, id)
	if err == nil && owner == "alice" && repo.paused.CompareAndSwap(false, true) {
		close(repo.started)
		<-repo.resume
	}
	return server, err
}

func TestSSHProviderCacheFillSerializesWithOwnerMutations(t *testing.T) {
	app, repo, _ := settingsTestApp(t, nil)
	ctx, cancel := context.WithTimeout(auth.WithUser(t.Context(), auth.User{ID: "alice"}), 3*time.Second)
	defer cancel()
	hostKey, key := sshTestKey(t)
	draft := settings.SSHServer{
		SSHServerInfo: settings.SSHServerInfo{Name: "Original", Address: "original.example.test:22", User: "worker",
			HostFingerprint: ssh.FingerprintSHA256(hostKey.PublicKey())},
		PrivateKey: key,
	}
	saved, err := app.SaveSSHServer(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	draft.SSHServerInfo = saved
	draft.Name = "Edited"
	paused := &pausedSSHLookup{SSHRepository: repo.Settings, started: make(chan struct{}), resume: make(chan struct{})}
	app.sshRuntime.repo = paused
	resume := sync.OnceFunc(func() { close(paused.resume) })
	defer resume()
	providerName := settings.SSHProviderName(saved.ID)
	resolved := make(chan error, 1)
	go func() {
		_, err := app.ResolveForAccount(ctx, "alice", providerName)
		resolved <- err
	}()
	select {
	case <-paused.started:
	case <-ctx.Done():
		t.Fatal("provider resolution did not load the saved settings")
	}
	saveCtx, cancelSave := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancelSave()
	if _, err := app.SaveSSHServer(saveCtx, draft); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("save during the same owner's cache fill returned %v, want a lock wait timeout", err)
	}
	removeCtx, cancelRemove := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancelRemove()
	if err := app.RemoveSSHServer(removeCtx, saved.ID); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("remove during the same owner's cache fill returned %v, want a lock wait timeout", err)
	}
	if _, err := app.SaveSSHServer(auth.WithUser(ctx, auth.User{ID: "bob"}), settings.SSHServer{
		SSHServerInfo: settings.SSHServerInfo{Name: "Independent", Address: draft.Address, User: draft.User,
			HostFingerprint: draft.HostFingerprint},
		PrivateKey: key,
	}); err != nil {
		t.Errorf("save for a different owner failed: %v", err)
	}
	resume()
	select {
	case err := <-resolved:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("provider resolution did not finish")
	}
	if _, err := app.SaveSSHServer(ctx, draft); err != nil {
		t.Fatal(err)
	}
	cacheKey := personalSSHKey{"alice", saved.ID}
	if _, ok := app.providers.Get(cacheKey); ok {
		t.Fatal("saving the server left its previous provider cached")
	}
	if _, err := app.ResolveForAccount(ctx, "alice", providerName); err != nil {
		t.Fatal(err)
	}
	if err := app.RemoveSSHServer(ctx, saved.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := app.providers.Get(cacheKey); ok {
		t.Fatal("removing the server left its provider cached")
	}
}

func TestAccountsCanBindAndSelectMultipleSSHServers(t *testing.T) {
	app, repo, query := settingsTestApp(t, nil)
	query = peekSettingsQuery(t, query)
	hostKey, key := sshTestKey(t)
	const serversPath = "/settings/ssh/servers"
	const saveSandbox = "/projects/default/sandbox/config"
	input := map[string]any{"id": "", "name": "East", "address": "east.example.test:22", "user": "worker",
		"template": "alpine:3", "hostFingerprint": ssh.FingerprintSHA256(hostKey.PublicKey()), "privateKey": key}
	add := func() string {
		t.Helper()
		response := query("alice", http.MethodPut, serversPath, input)
		var decoded struct {
			ID string
		}
		if err := json.Unmarshal([]byte(response), &decoded); err != nil || decoded.ID == "" ||
			strings.Contains(response, "PRIVATE KEY") {
			t.Fatalf("save SSH server or redact key: %s", response)
		}
		return decoded.ID
	}
	first := add()
	input["name"], input["address"] = "West", "west.example.test:2222"
	second := add()
	if first == second {
		t.Fatal("SSH servers reused an ID")
	}
	list := func(owner string) string {
		return query(owner, http.MethodGet, "/settings/ssh", nil) + query(owner, http.MethodGet, "/projects/default/sandbox", nil)
	}
	alice := list("alice")
	if !strings.Contains(alice, "East") || !strings.Contains(alice, "West") || strings.Contains(alice, "PRIVATE KEY") {
		t.Fatalf("account SSH servers: %s", alice)
	}
	if bob := list("bob"); strings.Contains(bob, "East") || strings.Contains(bob, "West") || strings.Contains(bob, "errors") {
		t.Fatalf("cross-account SSH servers: %s", bob)
	}
	defaultServer, err := repo.Settings.DefaultSSHServer(t.Context(), "alice")
	if err != nil || defaultServer.ID != first || defaultServer.PrivateKey != key {
		t.Fatal("default SSH server did not resolve with the expected credential")
	}
	if serialized, err := json.Marshal(defaultServer); err != nil || bytes.Contains(serialized, []byte("PRIVATE KEY")) {
		t.Fatal("SSH server could expose its credential when serialized")
	}
	provider := settings.SSHProviderName(second)
	update := sandboxInput(provider, "")
	if response := query("bob", http.MethodPut, saveSandbox, update); !strings.Contains(response, "SANDBOX_PROVIDER_UNAVAILABLE") {
		t.Fatalf("selected another account's SSH server: %s", response)
	}
	if response := query("alice", http.MethodPut, saveSandbox, update); response != "" {
		t.Fatalf("select SSH server: %s", response)
	}
	config, err := repo.Projects.ProjectSandboxConfig(t.Context(), "alice", "")
	if err != nil || config == nil || *config != (run.ProjectSandboxConfig{Provider: provider}) {
		t.Fatalf("project SSH setting: %+v, %v", config, err)
	}
	target, err := app.ResolveForAccount(t.Context(), "alice", provider)
	if err != nil || target.Provider == nil || target.Label != "West" {
		t.Fatalf("resolve selected account provider: %+v, %v", target, err)
	}
	secondPath := serversPath + "/" + url.PathEscape(second)
	if response := query("alice", http.MethodDelete, secondPath, nil); !strings.Contains(response, "SSH_SERVER_IN_USE") {
		t.Fatalf("removed a configured project's SSH server: %s", response)
	}
	newHostKey, newKey := sshTestKey(t)
	input["id"], input["name"], input["privateKey"] = second, "West renamed", newKey
	input["address"], input["user"] = "new-west.example.test:22", "new-user"
	input["hostFingerprint"] = ssh.FingerprintSHA256(newHostKey.PublicKey())
	if response := query("alice", http.MethodPut, serversPath, input); !strings.Contains(response, "West renamed") {
		t.Fatalf("edit server with a new address and key: %s", response)
	}
	stored, err := repo.Settings.SSHServer(t.Context(), "alice", second)
	if err != nil || stored.PrivateKey != newKey || stored.Address != input["address"] ||
		stored.User != input["user"] || stored.HostFingerprint != input["hostFingerprint"] {
		t.Fatal("editing an in-use SSH server did not update its connection settings and key")
	}
	if response := query("alice", http.MethodDelete, serversPath+"/"+url.PathEscape(first), nil); response != "" {
		t.Fatalf("remove unused SSH server: %s", response)
	}
}

func TestSSHConnectionAndSwitchAfterCleanupFailure(t *testing.T) {
	hostKey, key := sshTestKey(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	var dockerAvailable atomic.Bool
	go serveSSHTestHost(listener, hostKey, sshTestDocker(t), &dockerAvailable)
	t.Setenv("SHINONA_TRUSTED_SSH_ADDRESSES", listener.Addr().String())
	t.Setenv("E2B_API_KEY", "test-e2b-key")
	_, repo, query := settingsTestApp(t, nil)
	query = peekSettingsQuery(t, query)

	const testConnection = "/settings/ssh/connection-test"
	input := map[string]any{"id": "", "name": "", "address": listener.Addr().String(), "user": "worker",
		"template": "", "hostFingerprint": ssh.FingerprintSHA256(hostKey.PublicKey()), "privateKey": key}
	if response := query("alice", http.MethodPost, testConnection, input); !strings.Contains(response, "SSH_DOCKER_UNAVAILABLE") {
		t.Fatalf("check inaccessible Docker: %s", response)
	}
	dockerAvailable.Store(true)
	if response := query("alice", http.MethodPost, testConnection, input); response != "" {
		t.Fatalf("test draft with reachability, authentication and Docker: %s", response)
	}
	if servers, err := repo.Settings.SSHServers(t.Context(), "alice"); err != nil || len(servers) != 0 {
		t.Fatalf("test should not save the draft: %v", err)
	}

	input["name"] = "Test host"
	response := query("alice", http.MethodPut, "/settings/ssh/servers", input)
	var decoded struct {
		ID string
	}
	if err := json.Unmarshal([]byte(response), &decoded); err != nil || decoded.ID == "" {
		t.Fatalf("save SSH server: %s", response)
	}
	id := decoded.ID
	input["id"], input["privateKey"] = id, ""
	if response := query("alice", http.MethodPost, testConnection, input); response != "" {
		t.Fatalf("test SSH server with its saved key: %s", response)
	}
	if response := query("bob", http.MethodPost, testConnection, input); !strings.Contains(response, "SSH_SERVER_NOT_FOUND") {
		t.Fatalf("test another account's SSH server: %s", response)
	}
	wrongHostKey, wrongKey := sshTestKey(t)
	rawKey, err := ssh.ParseRawPrivateKey([]byte(key))
	if err != nil {
		t.Fatal(err)
	}
	encryptedKey, err := ssh.MarshalPrivateKeyWithPassphrase(rawKey, "", []byte("test passphrase"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ field, value, code string }{
		{"address", "missing-port.example.test", "SSH_INVALID_ADDRESS"},
		{"address", "127.0.0.2:22", "SSH_PRIVATE_ADDRESS"},
		{"user", " ", "SSH_INVALID_USER"},
		{"hostFingerprint", "SHA256:short", "SSH_INVALID_FINGERPRINT"},
		{"hostFingerprint", ssh.FingerprintSHA256(wrongHostKey.PublicKey()), "SSH_HOST_KEY_MISMATCH"},
		{"privateKey", "ssh-ed25519 public-key-only", "SSH_INVALID_PRIVATE_KEY"},
		{"privateKey", string(pem.EncodeToMemory(encryptedKey)), "SSH_ENCRYPTED_KEY"},
		{"privateKey", wrongKey, "SSH_AUTHENTICATION_FAILED"},
		{"user", "wrong-user", "SSH_AUTHENTICATION_FAILED"},
	} {
		draft := maps.Clone(input)
		draft[tc.field] = tc.value
		if tc.code == "SSH_PRIVATE_ADDRESS" {
			draft["privateKey"] = key
		}
		response := query("alice", http.MethodPost, testConnection, draft)
		if !strings.Contains(response, tc.code) || strings.Contains(response, "PRIVATE KEY-----") {
			t.Fatalf("SSH test with invalid %s should report %s: %s", tc.field, tc.code, response)
		}
	}

	const saveSandbox = "/projects/default/sandbox/config"
	provider := settings.SSHProviderName(id)
	if response := query("alice", http.MethodPut, saveSandbox, sandboxInput(provider, "")); response != "" {
		t.Fatalf("assign SSH provider: %s", response)
	}
	unsupported := map[string]any{"input": map[string]any{"provider": provider, "timeoutSeconds": 90, "onTimeout": "kill"}}
	if response := query("alice", http.MethodPut, saveSandbox, unsupported); !strings.Contains(response, "INVALID_PROJECT_SANDBOX") {
		t.Fatalf("SSH should reject an unsupported idle timeout: %s", response)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if response := query("alice", http.MethodPost, testConnection, input); !strings.Contains(response, "SSH_CONNECTION_REFUSED") {
		t.Fatalf("test a closed SSH port: %s", response)
	}
	response = query("alice", http.MethodPut, saveSandbox, sandboxInput("e2b", ""))
	if !strings.Contains(response, "PROJECT_SANDBOX_CLEANUP_FAILED") {
		t.Fatalf("switch requires confirmation when previous sandbox cannot be reached: %s", response)
	}
	response = query("alice", http.MethodPut, saveSandbox, sandboxInput("e2b", "ssh"))
	if !strings.Contains(response, "INVALID_PROJECT_SANDBOX") {
		t.Fatalf("skip cleanup for a different provider: %s", response)
	}
	config, err := repo.Projects.ProjectSandboxConfig(t.Context(), "alice", "")
	if err != nil || config == nil || config.Provider != provider {
		t.Fatalf("project should still use the previous provider: %+v, %v", config, err)
	}
	if response := query("alice", http.MethodPut, saveSandbox, sandboxInput("e2b", provider)); response != "" {
		t.Fatalf("switch to E2B after confirming cleanup can be skipped: %s", response)
	}
	if config, err := repo.Projects.ProjectSandboxConfig(t.Context(), "alice", ""); err != nil || config == nil || config.Provider != "e2b" {
		t.Fatalf("project should now use E2B: %+v, %v", config, err)
	}
}

func peekSettingsQuery(t *testing.T, query func(string, string, string, any) string) func(string, string, string, any) string {
	t.Helper()
	return func(owner, method, path string, body any) string {
		t.Helper()
		response := query(owner, method, path, body)
		for deadline := time.Now().Add(5 * time.Second); ; {
			var pending struct{ Status string }
			if json.Unmarshal([]byte(response), &pending) != nil || pending.Status != "pending" {
				return response
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s %s still pending: %s", method, path, response)
			}
			response = query(owner, http.MethodGet, sandboxPeekTestPath(t, []byte(response)), nil)
		}
	}
}

func sandboxInput(provider, skip string) map[string]any {
	return map[string]any{
		"input": map[string]string{"provider": provider}, "skipCleanupFor": skip,
	}
}

func TestRetainedSSHWorkspaceReusesConnection(t *testing.T) {
	hostKey, key := sshTestKey(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	t.Setenv("SHINONA_TRUSTED_SSH_ADDRESSES", listener.Addr().String())
	app, repo, query := settingsTestApp(t, nil)
	query = peekSettingsQuery(t, query)
	server := settings.SSHServer{
		SSHServerInfo: settings.SSHServerInfo{
			ID: "test-host", Name: "Test host", Address: listener.Addr().String(), User: "worker",
			Template: "alpine:3", HostFingerprint: ssh.FingerprintSHA256(hostKey.PublicKey()),
		},
		PrivateKey: key,
	}
	for _, owner := range []string{"alice", "bob"} {
		if err := repo.Settings.SaveSSHServer(t.Context(), owner, server, true); err != nil {
			t.Fatal(err)
		}
	}
	config := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, public ssh.PublicKey) (*ssh.Permissions, error) {
		if !bytes.Equal(public.Marshal(), hostKey.PublicKey().Marshal()) {
			return nil, errors.New("unexpected SSH key")
		}
		return nil, nil
	}}
	config.AddHostKey(hostKey)
	var state atomic.Value
	state.Store("running")
	const listing = "d\x00src\x00f\x00README.md\x00"
	var statusCalls, listCalls atomic.Int32
	accepted := make(chan net.Conn, 8)
	dockerPath := sshTestDocker(t)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			accepted <- conn
			go serveSSHTestConnection(conn, config, dockerPath, func(args []string) (string, uint32, bool) {
				current := state.Load().(string)
				switch {
				case args[0] == "ps":
					statusCalls.Add(1)
					if current == "" {
						return "", 0, true
					}
					return "container-id " + current + " hardened\n", 0, true
				case args[0] == "exec" && slices.Contains(args, "shinona-list"):
					listCalls.Add(1)
					if current != "running" {
						return "", 1, true
					}
					if args[len(args)-1] == "missing" {
						return "", 2, true
					}
					return listing, 0, true
				default:
					return "", 0, false
				}
			})
		}
	}()
	nextConnection := func() net.Conn {
		t.Helper()
		select {
		case conn := <-accepted:
			t.Cleanup(func() { _ = conn.Close() })
			return conn
		default:
			t.Fatal("expected a new SSH connection")
			return nil
		}
	}
	open := func(owner string) (sandbox.Workspace, []timing.Metric, error) {
		t.Helper()
		ctx, recorder := timing.WithRecorder(t.Context())
		target, err := app.ResolveForAccount(ctx, owner, settings.SSHProviderName(server.ID))
		if err != nil {
			t.Fatal(err)
		}
		provider, ok := target.Provider.(sandbox.ProjectProvider)
		if !ok {
			t.Fatal("expected a project provider")
		}
		ws, err := provider.OpenProject(ctx, sandbox.Spec{OwnerID: owner})
		return ws, recorder.Metrics(), err
	}
	release := func(owner string, wantConnect bool) sandbox.Workspace {
		t.Helper()
		ws, metrics, err := open(owner)
		if err != nil {
			t.Fatal(err)
		}
		if err := ws.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		hasMetric := func(name string) bool {
			return slices.ContainsFunc(metrics, func(metric timing.Metric) bool { return metric.Name == name })
		}
		if !hasMetric("ssh_project_status") || hasMetric("ssh_connect") != wantConnect ||
			hasMetric("ssh_dial") != wantConnect || hasMetric("ssh_handshake") != wantConnect {
			t.Fatalf("unexpected SSH timings: %+v", metrics)
		}
		return ws
	}

	first := release("alice", true)
	conn := nextConnection()
	release("alice", false)
	target, err := app.ResolveForAccount(t.Context(), "alice", settings.SSHProviderName(server.ID))
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := app.ResolveForAccount(t.Context(), "alice", settings.SSHProviderName(server.ID))
	if err != nil || target.Provider != resolved.Provider {
		t.Fatalf("unchanged SSH settings rebuilt the provider: %v", err)
	}
	for range 2 {
		ctx, recorder := timing.WithRecorder(t.Context())
		lease, err := target.Provider.Acquire(ctx, sandbox.Spec{OwnerID: "alice", Policy: sandbox.Shared})
		if err != nil {
			t.Fatal(err)
		}
		if err := lease.Close(ctx); err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(recorder.Metrics(), func(metric timing.Metric) bool { return metric.Name == "ssh_connect" }) {
			t.Fatal("agent lease did not reuse the SSH transport")
		}
	}
	if _, err := first.ReadFile(t.Context(), "file"); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("released workspace could still open a channel: %v", err)
	}
	state.Store("paused")
	if _, _, err := open("alice"); !errors.Is(err, sandbox.ErrWorkspaceMissing) {
		t.Fatalf("did not recheck the container state: %v", err)
	}
	managed := target.Provider.(sandbox.ManagedProjectProvider)
	spec := sandbox.Spec{OwnerID: "alice"}
	readStatus := func(dockerState string, projectState sandbox.ProjectState, wantConnect bool) {
		t.Helper()
		state.Store(dockerState)
		previous := statusCalls.Load()
		ctx, recorder := timing.WithRecorder(t.Context())
		got, err := managed.ProjectStatus(ctx, spec)
		if err != nil || got.State != projectState || statusCalls.Load()-previous != 1 {
			t.Fatalf("expected a fresh %q sandbox status, got %+v, %v", projectState, got, err)
		}
		metrics := recorder.Metrics()
		if slices.ContainsFunc(metrics, func(metric timing.Metric) bool { return metric.Name == "ssh_handshake" }) != wantConnect {
			t.Fatalf("unexpected SSH status timings: %+v", metrics)
		}
	}
	readStatus("paused", sandbox.ProjectPaused, false)
	readStatus("exited", sandbox.ProjectStopped, false)
	readStatus("", sandbox.ProjectNone, false)
	state.Store("running")
	if len(accepted) != 0 {
		t.Fatal("opened another connection for the same account and credentials")
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	readStatus("running", sandbox.ProjectRunning, true)
	conn = nextConnection()

	projectConfig := run.ProjectSandboxConfig{Provider: settings.SSHProviderName(server.ID)}
	if err := repo.Projects.SaveProjectSandboxConfig(t.Context(), "alice", "", projectConfig); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		var project struct {
			State     sandbox.ProjectState
			SandboxID string
		}
		body := query("alice", http.MethodGet, "/projects/default/sandbox", nil)
		err := json.Unmarshal([]byte(body), &project)
		if err != nil || project.State != sandbox.ProjectRunning || project.SandboxID != "container-id" {
			t.Fatalf("unexpected SSH sandbox response: %s", body)
		}
	}
	if len(accepted) != 0 {
		t.Fatal("the sandbox API did not reuse the SSH connection")
	}
	var session struct{ ID string }
	created := query("alice", http.MethodPost, "/sessions", map[string]any{})
	if err := json.Unmarshal([]byte(created), &session); err != nil || session.ID == "" {
		t.Fatalf("create SSH session: %s", created)
	}
	list := func(folder, want string, wantChecks int32) {
		t.Helper()
		beforeLists, beforeChecks := listCalls.Load(), statusCalls.Load()
		response := query("alice", http.MethodGet, "/sessions/"+session.ID+"/workspace/files?path="+folder, nil)
		if !strings.Contains(response, want) {
			t.Fatalf("list %q: %s", folder, response)
		}
		if lists, checks := listCalls.Load()-beforeLists, statusCalls.Load()-beforeChecks; lists != 1 || checks != wantChecks {
			t.Fatalf("list %q made %d directory calls and %d status checks, want 1 and %d", folder, lists, checks, wantChecks)
		}
	}
	list(".", `"name":"README.md"`, 0)
	list("missing", "WORKSPACE_INVALID_PATH", 1)
	for _, unavailable := range []string{"paused", "exited", ""} {
		state.Store(unavailable)
		list(".", "WORKSPACE_UNAVAILABLE", 1)
	}
	state.Store("running")
	if len(accepted) != 0 {
		t.Fatal("directory requests did not reuse the connection")
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	list(".", `"name":"README.md"`, 0)
	nextConnection()

	keyPath := filepath.Join(t.TempDir(), "instance.key")
	if err := os.WriteFile(keyPath, []byte(key), 0600); err != nil {
		t.Fatal(err)
	}
	instance, err := app.sshSandboxProvider(settings.Values{
		settings.SSHAddress: server.Address, settings.SSHUser: server.User, settings.SSHTemplate: server.Template,
		settings.SSHHostFingerprint: server.HostFingerprint, settings.SSHKeyPath: keyPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := instance.(sandbox.ManagedProjectProvider).ProjectStatus(t.Context(), spec)
	if err != nil || got.State != sandbox.ProjectRunning {
		t.Fatalf("instance sandbox status: %+v, %v", got, err)
	}
	nextConnection()
	readStatus("running", sandbox.ProjectRunning, false)

	release("bob", true)
	nextConnection()
	server.User = "new-user"
	if err := repo.Settings.SaveSSHServer(t.Context(), "alice", server, false); err != nil {
		t.Fatal(err)
	}
	release("alice", true)
	nextConnection()

	otherKey, otherPrivateKey := sshTestKey(t)
	otherHost := server
	otherHost.HostFingerprint = ssh.FingerprintSHA256(otherKey.PublicKey())
	if err := repo.Settings.SaveSSHServer(t.Context(), "alice", otherHost, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := open("alice"); !errors.Is(err, sshsandbox.ErrHostKeyMismatch) {
		t.Fatalf("changed host pin reused an authenticated transport: %v", err)
	}
	nextConnection()

	otherCredential := server
	otherCredential.PrivateKey = otherPrivateKey
	if err := repo.Settings.SaveSSHServer(t.Context(), "alice", otherCredential, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := open("alice"); !errors.Is(err, sshsandbox.ErrHandshake) {
		t.Fatalf("changed client key reused an authenticated transport: %v", err)
	}
	nextConnection()
}

func sshTestKey(t *testing.T) (ssh.Signer, string) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(private, "")
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return signer, strings.TrimSpace(string(pem.EncodeToMemory(block)))
}

func sshTestDocker(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\nprintf '%s\\000' \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return dir + string(os.PathListSeparator) + os.Getenv("PATH")
}

func serveSSHTestHost(listener net.Listener, key ssh.Signer, dockerPath string, dockerAvailable *atomic.Bool) {
	config := &ssh.ServerConfig{PublicKeyCallback: func(conn ssh.ConnMetadata, public ssh.PublicKey) (*ssh.Permissions, error) {
		if conn.User() != "worker" || !bytes.Equal(public.Marshal(), key.PublicKey().Marshal()) {
			return nil, errors.New("unexpected SSH user or key")
		}
		return nil, nil
	}}
	config.AddHostKey(key)
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		serveSSHTestConnection(conn, config, dockerPath, func(args []string) (string, uint32, bool) {
			ok := slices.Equal(args, []string{"info", "--format", "{{.ServerVersion}}\n"})
			if dockerAvailable.Load() {
				return "", 0, ok
			}
			return "", 1, ok
		})
	}
}

func serveSSHTestConnection(conn net.Conn, config *ssh.ServerConfig, dockerPath string, execute func([]string) (string, uint32, bool)) {
	defer func() { _ = conn.Close() }()
	_, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	for incoming := range channels {
		channel, requests, err := incoming.Accept()
		if err != nil {
			return
		}
		request, open := <-requests
		if open {
			var payload struct{ Command string }
			var output string
			var status struct{ Code uint32 }
			var ok bool
			if request.Type == "exec" && ssh.Unmarshal(request.Payload, &payload) == nil {
				command := exec.Command("sh", "-c", payload.Command)
				command.Env = append(command.Environ(), "PATH="+dockerPath)
				if args, err := command.Output(); err == nil && len(args) > 0 && args[len(args)-1] == 0 {
					output, status.Code, ok = execute(strings.Split(string(args[:len(args)-1]), "\x00"))
				}
			}
			_ = request.Reply(ok, nil)
			if ok {
				_, _ = io.WriteString(channel, output)
				_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(status))
			}
		}
		_ = channel.Close()
	}
}

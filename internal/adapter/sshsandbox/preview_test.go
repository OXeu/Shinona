package sshsandbox

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/OXeu/shinona/internal/sandbox"
)

func TestPreviewTargetTunnelsToContainer(t *testing.T) {
	var channels atomic.Int32
	provider := sshFixtureProvider(t, time.Second, func(channel ssh.Channel, requests <-chan *ssh.Request) {
		if channels.Add(1) != 1 {
			_, _ = io.Copy(channel, channel)
			return
		}
		request, ok := <-requests
		if !ok || request.Type != "exec" {
			t.Error("expected a Docker inspect command")
			return
		}
		var payload struct{ Command string }
		if err := ssh.Unmarshal(request.Payload, &payload); err != nil {
			t.Error(err)
			return
		}
		want, err := dockerCommand([]string{"inspect", "-f", previewIPFormat, "fixture-container"})
		if err != nil || payload.Command != want {
			t.Errorf("inspect command = %q, want %q (%v)", payload.Command, want, err)
		}
		_ = request.Reply(true, nil)
		_, _ = io.WriteString(channel, "\n172.18.0.3\n172.19.0.4\n")
		_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{}))
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ws, err := provider.connect(ctx, sandbox.Spec{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ws.Close(context.Background()) }()
	ws.name = "fixture-container"
	target, err := ws.PreviewTarget(ctx, 8080)
	if err != nil {
		t.Fatal(err)
	}
	if target.TargetURL.String() != "http://172.18.0.3:8080" || target.NativeURL != "" || target.DialContext == nil || target.Close == nil {
		t.Fatalf("unexpected preview target: %+v", target)
	}
	tunnel, err := target.DialContext(ctx, "tcp", "ignored.example:9999")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tunnel.Close() }()
	if _, err := io.WriteString(tunnel, "echo"); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 4)
	if _, err := io.ReadFull(tunnel, got); err != nil || string(got) != "echo" {
		t.Fatalf("tunnel read = %q, %v", got, err)
	}
	if channels.Load() != 2 {
		t.Errorf("opened %d SSH channels, want one exec and one tunnel", channels.Load())
	}
	if err := target.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := target.DialContext(ctx, "tcp", target.TargetURL.Host); !errors.Is(err, context.Canceled) {
		t.Errorf("dial after target closed returned %v", err)
	}
	if ws.closed.Load() {
		t.Error("closing a preview target closed the workspace")
	}
}

func TestPreviewIPv4(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{input: "\n\n"},
		{input: "::1 invalid 0.0.0.0 127.0.0.1"},
		{input: "\n::1 172.18.0.3\n172.19.0.4", want: "172.18.0.3"},
	} {
		if ip := previewIPv4(tc.input); ip != tc.want {
			t.Errorf("previewIPv4(%q) = %q, want %q", tc.input, ip, tc.want)
		}
	}
}

func TestPreviewTargetRejectsInvalidPorts(t *testing.T) {
	ws := &workspace{}
	for _, port := range []int{-1, 0, 65536} {
		if _, err := ws.PreviewTarget(t.Context(), port); !errors.Is(err, sandbox.ErrInvalidPort) {
			t.Errorf("port %d returned %v", port, err)
		}
	}
}

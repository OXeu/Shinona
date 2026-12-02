package sshsandbox

import (
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/OXeu/shinona/internal/sandbox"
)

func TestDockerProjectSnapshot(t *testing.T) {
	const tag = "shinona-snap-aabb"
	const ref = "shinona-snapshot:" + tag
	const container = "retained-container"
	const size = 5 << 30
	status := snapshotDockerReply{prefix: "exec docker 'ps' ", stdout: container + " running hardened\n"}
	commit := snapshotDockerReply{
		command: "exec docker 'commit' '--change' 'LABEL org.shinona.snapshot=1' '--' '" + container + "' '" + ref + "'",
	}
	inspect := snapshotDockerReply{command: "exec docker 'image' 'inspect' '--format' '{{.Size}}' '--' '" + ref + "'", stdout: "5368709120\n"}
	label := snapshotDockerReply{command: dockerSnapshotLabelCommand(ref), stdout: "1\n"}
	remove := snapshotDockerReply{command: "exec docker 'image' 'rm' '-f' '--' '" + ref + "'"}
	spec := sandbox.Spec{OwnerID: "owner", ProjectID: "project", Policy: sandbox.Shared}

	t.Run("capture and remove", func(t *testing.T) {
		provider := snapshotDockerFixture(t, status, commit, inspect, label, remove)
		artifact, err := provider.CreateSnapshot(t.Context(), spec, tag)
		want := sandbox.SnapshotArtifact{TemplateRef: ref, SourceSandboxID: container, SizeBytes: size}
		if err != nil || artifact != want {
			t.Fatalf("snapshot = %+v, %v, want %+v", artifact, err, want)
		}
		if err := provider.DeleteSnapshot(t.Context(), ref); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("missing project", func(t *testing.T) {
		status.stdout = ""
		provider := snapshotDockerFixture(t, status)
		if _, err := provider.CreateSnapshot(t.Context(), spec, tag); !errors.Is(err, sandbox.ErrWorkspaceMissing) {
			t.Fatalf("snapshot of absent project = %v", err)
		}
	})
	t.Run("size failure discards image", func(t *testing.T) {
		status.stdout = container + " running hardened\n"
		inspect.stdout = "unknown"
		provider := snapshotDockerFixture(t, status, commit, inspect, label, remove)
		if _, err := provider.CreateSnapshot(t.Context(), spec, tag); err == nil {
			t.Fatal("snapshot succeeded with an invalid size")
		}
	})
}

func TestDockerSnapshotDeletionRequiresSnapshotImage(t *testing.T) {
	const ref = "shinona-snapshot:tag"
	t.Run("reject arbitrary refs", func(t *testing.T) {
		provider := snapshotDockerFixture(t)
		for _, invalid := range []string{"ubuntu:latest", "shinona-snapshot:", ref + " extra", ref + "/image:latest"} {
			if err := provider.DeleteSnapshot(t.Context(), invalid); err == nil {
				t.Errorf("accepted reference %q", invalid)
			}
		}
	})
	t.Run("reject unlabelled image", func(t *testing.T) {
		provider := snapshotDockerFixture(t, snapshotDockerReply{command: dockerSnapshotLabelCommand(ref), stdout: "<no value>\n"})
		if err := provider.DeleteSnapshot(t.Context(), ref); err == nil {
			t.Fatal("deleted an unlabelled image")
		}
	})
	t.Run("already gone", func(t *testing.T) {
		provider := snapshotDockerFixture(t, snapshotDockerReply{
			command: dockerSnapshotLabelCommand(ref),
			stderr:  "Error response from daemon: No such image: " + ref,
			status:  1,
		})
		if err := provider.DeleteSnapshot(t.Context(), ref); err != nil {
			t.Fatal(err)
		}
	})
}

func dockerSnapshotLabelCommand(ref string) string {
	return `exec docker 'image' 'inspect' '--format' '{{index .Config.Labels "org.shinona.snapshot"}}' '--' '` + ref + "'"
}

type snapshotDockerReply struct {
	command, prefix, stdout, stderr string
	status                          uint32
}

func snapshotDockerFixture(t *testing.T, replies ...snapshotDockerReply) *Provider {
	t.Helper()
	var calls atomic.Int32
	t.Cleanup(func() {
		if got := int(calls.Load()); got != len(replies) {
			t.Errorf("Docker requests = %d, want %d", got, len(replies))
		}
	})
	return sshFixtureProvider(t, time.Second, func(channel ssh.Channel, requests <-chan *ssh.Request) {
		request, ok := <-requests
		if !ok || request.Type != "exec" {
			t.Error("expected a Docker command")
			return
		}
		var exec struct{ Command string }
		if err := ssh.Unmarshal(request.Payload, &exec); err != nil {
			t.Error(err)
			return
		}
		index := int(calls.Add(1)) - 1
		if index >= len(replies) {
			t.Errorf("unexpected Docker request %q", exec.Command)
			return
		}
		reply := replies[index]
		if reply.command != "" && reply.command != exec.Command || reply.prefix != "" && !strings.HasPrefix(exec.Command, reply.prefix) {
			t.Errorf("Docker request %d = %q, want %q or prefix %q", index, exec.Command, reply.command, reply.prefix)
		}
		_ = request.Reply(true, nil)
		_, _ = io.WriteString(channel, reply.stdout)
		_, _ = io.WriteString(channel.Stderr(), reply.stderr)
		_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{reply.status}))
	})
}

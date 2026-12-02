package sshsandbox

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/OXeu/shinona/internal/sandbox"
)

const (
	snapshotImagePrefix = "shinona-snapshot:"
	snapshotImageLabel  = "org.shinona.snapshot"
)

var snapshotImageTag = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)

var _ sandbox.SnapshotProvider = (*Provider)(nil)

func (p *Provider) CreateSnapshot(ctx context.Context, spec sandbox.Spec, tag string) (sandbox.SnapshotArtifact, error) {
	if !snapshotImageTag.MatchString(tag) {
		return sandbox.SnapshotArtifact{}, errors.New("invalid Docker snapshot tag")
	}
	release, err := p.lockProject(ctx, spec)
	if err != nil {
		return sandbox.SnapshotArtifact{}, err
	}
	defer release()
	ws, status, err := p.openProjectStatus(ctx, spec)
	if err != nil {
		return sandbox.SnapshotArtifact{}, err
	}
	defer func() { _ = ws.Close(ctx) }()
	if status.ID == "" {
		return sandbox.SnapshotArtifact{}, sandbox.ErrWorkspaceMissing
	}
	ref := snapshotImagePrefix + tag
	if err := ws.docker(ctx, "commit", "--change", "LABEL "+snapshotImageLabel+"=1", "--", status.ID, ref); err != nil {
		return sandbox.SnapshotArtifact{}, fmt.Errorf("commit project sandbox: %w", err)
	}
	size, err := ws.snapshotImageSize(ctx, ref)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.cleanup)
		defer cancel()
		return sandbox.SnapshotArtifact{}, errors.Join(err, p.DeleteSnapshot(cleanup, ref))
	}
	return sandbox.SnapshotArtifact{TemplateRef: ref, SourceSandboxID: status.ID, SizeBytes: size}, nil
}

func (w *workspace) snapshotImageSize(ctx context.Context, ref string) (int64, error) {
	result, err := w.command(ctx, nil, sandbox.DefaultOutputLimit, "image", "inspect", "--format", "{{.Size}}", "--", ref)
	if err := commandError(result, err); err != nil {
		return 0, fmt.Errorf("inspect Docker snapshot size: %w", err)
	}
	size, err := strconv.ParseInt(strings.TrimSpace(result.Stdout), 10, 64)
	if err != nil || size < 0 {
		return 0, errors.New("invalid snapshot image size from Docker")
	}
	return size, nil
}

func (p *Provider) DeleteSnapshot(ctx context.Context, ref string) error {
	tag, ok := strings.CutPrefix(ref, snapshotImagePrefix)
	if !ok || !snapshotImageTag.MatchString(tag) {
		return errors.New("invalid Docker snapshot image reference")
	}
	client, err := p.connectClient(ctx)
	if err != nil {
		return err
	}
	ws := p.newWorkspace(client, sandbox.Spec{})
	defer func() { _ = ws.Close(ctx) }()
	const label = `{{index .Config.Labels "` + snapshotImageLabel + `"}}`
	result, err := ws.command(ctx, nil, sandbox.DefaultOutputLimit, "image", "inspect", "--format", label, "--", ref)
	if missingSnapshotImage(result, err) {
		return nil
	}
	if err := commandError(result, err); err != nil {
		return err
	}
	if strings.TrimSpace(result.Stdout) != "1" {
		return errors.New("image is missing the Shinona snapshot label")
	}
	result, err = ws.command(ctx, nil, sandbox.DefaultOutputLimit, "image", "rm", "-f", "--", ref)
	if missingSnapshotImage(result, err) {
		return nil
	}
	return commandError(result, err)
}

func missingSnapshotImage(result sandbox.Result, err error) bool {
	return err == nil && result.ExitCode != 0 && strings.Contains(result.Stderr, "No such image:")
}

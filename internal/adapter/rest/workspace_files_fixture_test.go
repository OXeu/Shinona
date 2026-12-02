package rest

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
	"uuid"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/sqlstore"
	"github.com/OXeu/shinona/internal/run"
	"github.com/OXeu/shinona/internal/sandbox"
)

func workspaceFileRoutes(t *testing.T, ws sandbox.Workspace) (*sqlstore.Database, *gin.Engine, *workspaceFilesProvider, string) {
	t.Helper()
	db, _ := restFixture(t)
	provider := &workspaceFilesProvider{box: ws}
	resolve := func(context.Context, string, string) (run.Target, error) { return run.Target{Provider: provider}, nil }
	newID := func() string { return uuid.New().String() }
	service := run.NewService(db.RunStores(), resolve, newID, &run.Controls{}, nil, run.DefaultWorkspaceTimeouts())
	session, err := service.CreateSession(t.Context(), "alice", "")
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	Register(router.Group(Prefix), service, fixtureSettings(), slog.New(slog.DiscardHandler), DefaultConfig())
	return db, router, provider, session.ID
}

type workspaceFilesProvider struct {
	workspaceProjectFixture
	opens, inspections int
}

func (p *workspaceFilesProvider) OpenProject(ctx context.Context, spec sandbox.Spec) (sandbox.Workspace, error) {
	p.opens++
	return p.workspaceProjectFixture.OpenProject(ctx, spec)
}

func (p *workspaceFilesProvider) InspectProject(ctx context.Context, spec sandbox.Spec,
	inspect func(context.Context, sandbox.Workspace) error,
) error {
	p.inspections++
	ws, err := p.workspaceProjectFixture.OpenProject(ctx, spec)
	if err != nil {
		return err
	}
	return inspect(ctx, ws)
}

// Model the sandbox transfer protocol. The workspace package exercises the
// shell scripts and archive handling against a real filesystem.
type fileTransferWorkspace struct {
	sandbox.Workspace
	files map[string][]byte
	dirs  map[string]bool
	parts map[string][]byte
}

const transferStage = ".shinona-io.fixture000"

func (w *fileTransferWorkspace) Close(context.Context) error { return nil }

func (w *fileTransferWorkspace) Exec(_ context.Context, cmd sandbox.Command) (sandbox.Result, error) {
	if cmd.Program != "sh" || len(cmd.Args) < 4 || cmd.Args[2] != "shinona-file-io" {
		return sandbox.Result{}, fmt.Errorf("unexpected file command: %v", cmd.Args)
	}
	script, args := cmd.Args[1], cmd.Args[3:]
	switch {
	case strings.Contains(script, "mktemp -d"):
		return w.stage(args[0])
	case strings.Contains(script, "mv -fT"):
		w.files[path.Join(args[0], args[1])] = bytes.Join(w.orderedParts(), nil)
	case strings.Contains(script, "tar -czf"):
		return w.download(args, "archive-fixture:"+path.Join(args[0], args[1]))
	case strings.Contains(script, "exec 3<"):
		return w.download(args, path.Join(args[0], args[1]))
	case strings.Contains(script, "mkdir --"):
		w.dirs[args[0]] = true
	case strings.Contains(script, "rm -rf"):
		if !strings.HasPrefix(args[1], ".shinona-io.") {
			delete(w.files, path.Join(args[0], args[1]))
		}
	case len(args) == 1 && (args[0] == "." || w.dirs[args[0]]):
		return sandbox.Result{}, nil
	default:
		return sandbox.Result{}, fmt.Errorf("unexpected file operation with arguments %v", args)
	}
	return sandbox.Result{}, nil
}

func (w *fileTransferWorkspace) stage(dir string) (sandbox.Result, error) {
	if dir != "." && !w.dirs[dir] {
		return sandbox.Result{ExitCode: 2}, nil
	}
	w.parts = make(map[string][]byte)
	return sandbox.Result{Stdout: path.Join(dir, transferStage) + "\n"}, nil
}

func (w *fileTransferWorkspace) download(args []string, name string) (sandbox.Result, error) {
	data, ok := w.files[name]
	if !ok {
		return sandbox.Result{ExitCode: 2}, nil
	}
	index := 0
	for part := range slices.Chunk(data, sandbox.MaxFileBytes) {
		w.parts[partName(args[2], index)] = part
		index++
	}
	return sandbox.Result{Stdout: strconv.Itoa(len(data)) + "\n"}, nil
}

func (w *fileTransferWorkspace) orderedParts() [][]byte {
	parts := make([][]byte, len(w.parts))
	for name, data := range w.parts {
		index, _ := strconv.Atoi(strings.TrimPrefix(path.Base(name), "part-"))
		parts[index] = data
	}
	return parts
}

func (w *fileTransferWorkspace) ReadFile(_ context.Context, name string) ([]byte, error) {
	data, ok := w.parts[name]
	if !ok {
		return nil, fmt.Errorf("missing transfer part %q", name)
	}
	return data, nil
}

func (w *fileTransferWorkspace) WriteFile(_ context.Context, name string, data []byte) error {
	w.parts[name] = bytes.Clone(data)
	return nil
}

func partName(stage string, index int) string {
	return fmt.Sprintf("%s/part-%04d", stage, index)
}

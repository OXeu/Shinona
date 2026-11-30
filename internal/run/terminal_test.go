package run

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

const (
	terminalTestOwner   = "owner"
	terminalTestProject = "project"
	terminalTestSession = "session"
	terminalTestID      = "tab"
)

func TestTerminalsInspectRetainedWorkspace(t *testing.T) {
	provider := &terminalTestProvider{t: t}
	inspector := &terminalTestInspector{terminalTestProvider: provider}
	service := newTerminalTestService(inspector, newTerminalTestRepository())
	tabs, err := service.Terminals(t.Context(), terminalTestOwner, terminalTestSession)
	if err != nil || tabs == nil || len(tabs) != 0 {
		t.Fatalf("list without workspace = %v, %v", tabs, err)
	}

	provider.workspace = &terminalTestWorkspace{exec: func(_ context.Context, cmd sandbox.Command) (sandbox.Result, error) {
		assertTerminalCommand(t, cmd, "terminal-list", terminalTestSession)
		return sandbox.Result{Stdout: "OK\nsecond 2 running\nfirst 1 starting\n"}, nil
	}}
	tabs, err = service.Terminals(t.Context(), terminalTestOwner, terminalTestSession)
	want := []TerminalTab{{ID: "first", Number: 1}, {ID: "second", Number: 2}}
	if err != nil || !slices.Equal(tabs, want) {
		t.Fatalf("list = %v, %v, want %v", tabs, err, want)
	}
	if provider.opens != 0 || provider.acquires != 0 || inspector.inspections != 2 || provider.workspace.closes != 1 {
		t.Fatalf("workspace use = opens %d, acquires %d, inspections %d, closes %d",
			provider.opens, provider.acquires, inspector.inspections, provider.workspace.closes)
	}
}

func TestStartTerminalProvisionsWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name      string
		size      sandbox.TerminalSize
		cols      string
		rows      string
		output    string
		err       error
		acquires  int
		invalid   bool
		exclusive bool
	}{
		{name: "default size", cols: "80", rows: "24", output: "OK\ntab 2 starting\n", acquires: 1},
		{name: "explicit size", size: sandbox.TerminalSize{Cols: 120, Rows: 40}, cols: "120", rows: "40",
			output: "OK\ntab 2 running\n", acquires: 1},
		{name: "limit", cols: "80", rows: "24", output: "LIMIT\n", err: ErrTerminalLimit, acquires: 1},
		{name: "unavailable", cols: "80", rows: "24", output: "UNAVAILABLE\n", err: ErrTerminalUnavailable, acquires: 1},
		{name: "busy", exclusive: true, err: ErrWorkspaceBusy},
		{name: "invalid size", size: sandbox.TerminalSize{Cols: 80}, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			box := &terminalTestWorkspace{exec: func(ctx context.Context, cmd sandbox.Command) (sandbox.Result, error) {
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > DefaultWorkspaceTimeouts().Operation {
					t.Fatalf("create deadline = %v, %t", deadline, ok)
				}
				assertTerminalCommand(t, cmd, "terminal-create", "session", "tab", tc.cols, tc.rows, "8", "32")
				return sandbox.Result{Stdout: tc.output}, nil
			}}
			provider := &terminalTestProvider{t: t, provision: box}
			service := newTerminalTestService(provider, newTerminalTestRepository())
			if tc.exclusive {
				release, ok := service.tryProjectChange(terminalTestOwner, terminalTestProject)
				if !ok {
					t.Fatal("could not lock project")
				}
				defer release()
			}
			tab, err := service.StartTerminal(t.Context(), terminalTestOwner, terminalTestSession, tc.size)
			if tc.invalid {
				if err == nil {
					t.Fatal("start accepted a partial size")
				}
			} else if !errors.Is(err, tc.err) {
				t.Fatalf("start error = %v, want %v", err, tc.err)
			}
			if err == nil && tab != (TerminalTab{ID: terminalTestID, Number: 2}) {
				t.Fatalf("start tab = %+v", tab)
			}
			if provider.acquires != tc.acquires || provider.opens != 0 || box.closes != tc.acquires {
				t.Fatalf("workspace use = acquires %d, opens %d, closes %d", provider.acquires, provider.opens, box.closes)
			}
		})
	}
}

func TestTerminalOperationsUseRetainedWorkspace(t *testing.T) {
	offset := uint64(0)
	size := sandbox.TerminalSize{Cols: 100, Rows: 50}
	chunk := strconv.Itoa(sandbox.TerminalPollChunkSize)
	running := TerminalPollResult{State: TerminalRunning, Offset: 18, Data: []byte{0, 255}, More: true, Truncated: true}
	exited := TerminalPollResult{State: TerminalExited, Offset: 2, Data: []byte("hi")}
	for _, tc := range []struct {
		name, output string
		args         []string
		poll         TerminalPollResult
	}{
		{name: "poll", args: []string{"16", chunk, "0"}, output: "OK running 18 1 1\nAP8=\n", poll: running},
		{name: "input", args: []string{"", chunk, "40", "AP8="}, output: "OK\n"},
		{name: "input with offset", args: []string{"0", chunk, "40", "AP8="}, output: "OK exited 2 0 0\naGk=\n", poll: exited},
		{name: "resize", args: []string{"100", "50"}, output: "OK\n"},
		{name: "close", output: "OK\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &terminalTestProvider{t: t}
			provider.workspace = &terminalTestWorkspace{exec: func(_ context.Context, cmd sandbox.Command) (sandbox.Result, error) {
				name := tc.name
				if name == "input with offset" {
					name = "input"
				}
				args := append([]string{terminalTestSession, terminalTestID}, tc.args...)
				assertTerminalCommand(t, cmd, "terminal-"+name, args...)
				return sandbox.Result{Stdout: tc.output}, nil
			}}
			service := newTerminalTestService(provider, newTerminalTestRepository())
			ctx, owner, session, id := t.Context(), terminalTestOwner, terminalTestSession, terminalTestID
			var result TerminalPollResult
			var err error
			switch tc.name {
			case "poll":
				result, err = service.PollTerminal(ctx, owner, session, id, 16)
			case "input":
				result, err = service.TerminalInput(ctx, owner, session, id, []byte{0, 255}, nil)
			case "input with offset":
				result, err = service.TerminalInput(ctx, owner, session, id, []byte{0, 255}, &offset)
			case "resize":
				err = service.ResizeTerminal(ctx, owner, session, id, size)
			case "close":
				err = service.StopTerminal(ctx, owner, session, id)
			}
			if err != nil || result.State != tc.poll.State || result.Offset != tc.poll.Offset ||
				result.More != tc.poll.More || result.Truncated != tc.poll.Truncated || !slices.Equal(result.Data, tc.poll.Data) {
				t.Fatalf("operation = %+v, %v, want %+v", result, err, tc.poll)
			}
			if provider.opens != 1 || provider.acquires != 0 || provider.workspace.closes != 1 {
				t.Fatalf("workspace use = opens %d, acquires %d, closes %d", provider.opens, provider.acquires, provider.workspace.closes)
			}
		})
	}
}

func TestTerminalOperationErrors(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		want         error
	}{
		{name: "missing workspace", want: ErrTerminalNotFound},
		{name: "missing terminal", output: "NOT_FOUND\n", want: ErrTerminalNotFound},
		{name: "unavailable terminal", output: "UNAVAILABLE\n", want: ErrTerminalUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &terminalTestProvider{t: t}
			if tc.output != "" {
				provider.workspace = &terminalTestWorkspace{exec: func(context.Context, sandbox.Command) (sandbox.Result, error) {
					return sandbox.Result{Stdout: tc.output}, nil
				}}
			}
			service := newTerminalTestService(provider, newTerminalTestRepository())
			ctx, owner, session, id := t.Context(), terminalTestOwner, terminalTestSession, terminalTestID
			_, pollErr := service.PollTerminal(ctx, owner, session, id, 0)
			_, inputErr := service.TerminalInput(ctx, owner, session, id, []byte("x"), nil)
			resizeErr := service.ResizeTerminal(ctx, owner, session, id, sandbox.TerminalSize{Cols: 80, Rows: 24})
			stopErr := service.StopTerminal(ctx, owner, session, id)
			for _, err := range []error{pollErr, inputErr, resizeErr, stopErr} {
				if !errors.Is(err, tc.want) {
					t.Errorf("error = %v, want %v", err, tc.want)
				}
			}
		})
	}
}

func TestTerminalOperationsOverlapAcrossSessions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered, resume := make(chan struct{}), make(chan struct{})
		box := &terminalTestWorkspace{exec: func(_ context.Context, cmd sandbox.Command) (sandbox.Result, error) {
			if cmd.Args[4] == terminalTestSession {
				close(entered)
				<-resume
			}
			return sandbox.Result{Stdout: "OK\n"}, nil
		}}
		repo := newTerminalTestRepository()
		repo.projects[sessionKey{terminalTestOwner, "other"}] = terminalTestProject
		provider := terminalTestProvider{t: t, workspace: box}
		service := newTerminalTestService(&terminalTestInspector{terminalTestProvider: &provider}, repo)
		first := make(chan error, 1)
		go func() {
			_, err := service.Terminals(t.Context(), terminalTestOwner, terminalTestSession)
			first <- err
		}()
		<-entered
		_, err := service.Terminals(t.Context(), terminalTestOwner, "other")
		close(resume)
		if firstErr := <-first; err != nil || firstErr != nil {
			t.Fatalf("overlapping lists returned %v and %v", firstErr, err)
		}
	})
}

func TestArchiveSessionClosesSessionTerminals(t *testing.T) {
	for _, name := range []string{"retained", "missing", "unreachable", "archive rejected"} {
		t.Run(name, func(t *testing.T) {
			repo := newTerminalTestRepository()
			provider := &terminalTestProvider{t: t}
			if name != "missing" {
				provider.workspace = &terminalTestWorkspace{exec: func(ctx context.Context, cmd sandbox.Command) (sandbox.Result, error) {
					assertTerminalCommand(t, cmd, "terminal-close-session", terminalTestSession)
					if !repo.archived.Load() {
						t.Fatal("terminal cleanup ran before archive committed")
					}
					if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > DefaultWorkspaceTimeouts().Cleanup {
						t.Fatalf("cleanup deadline = %v, %t", deadline, ok)
					}
					if name == "unreachable" {
						return sandbox.Result{}, errors.New("provider unreachable")
					}
					return sandbox.Result{Stdout: "OK\n"}, nil
				}}
			}
			wantOpens := 1
			if name == "archive rejected" {
				repo.archiveErr = ErrActiveRun
				wantOpens = 0
			}
			service := newTerminalTestService(provider, repo)
			err := service.ArchiveSession(t.Context(), terminalTestOwner, terminalTestSession)
			if !errors.Is(err, repo.archiveErr) || provider.opens != wantOpens || provider.acquires != 0 {
				t.Fatalf("archive = %v, opens %d, acquires %d", err, provider.opens, provider.acquires)
			}
		})
	}
}

func TestTerminalStartClosesTabCreatedDuringArchive(t *testing.T) {
	repo := newTerminalTestRepository()
	provider := &terminalTestProvider{t: t}
	service := newTerminalTestService(provider, repo)
	var commands []string
	provider.provision = &terminalTestWorkspace{exec: func(ctx context.Context, cmd sandbox.Command) (sandbox.Result, error) {
		name := cmd.Args[2]
		commands = append(commands, name)
		switch name {
		case "terminal-create":
			if err := service.ArchiveSession(ctx, terminalTestOwner, terminalTestSession); err != nil {
				t.Fatal(err)
			}
			return sandbox.Result{Stdout: "OK\ntab 1 starting\n"}, nil
		case "terminal-close":
			assertTerminalCommand(t, cmd, name, terminalTestSession, terminalTestID)
		}
		return sandbox.Result{Stdout: "OK\n"}, nil
	}}
	_, err := service.StartTerminal(t.Context(), terminalTestOwner, terminalTestSession, sandbox.TerminalSize{})
	if !errors.Is(err, ErrSession) {
		t.Fatalf("start during archive = %v, want %v", err, ErrSession)
	}
	if want := []string{"terminal-create", "terminal-close-session", "terminal-close"}; !slices.Equal(commands, want) {
		t.Fatalf("commands = %v, want %v", commands, want)
	}
}

type terminalTestRepository struct {
	workspaceTestRepository
	archived   atomic.Bool
	archiveErr error
}

func newTerminalTestRepository() *terminalTestRepository {
	return &terminalTestRepository{workspaceTestRepository: workspaceTestRepository{
		projects: map[sessionKey]string{{terminalTestOwner, terminalTestSession}: terminalTestProject},
	}}
}

func (r *terminalTestRepository) SessionProject(ctx context.Context, owner, id string) (string, error) {
	if id == terminalTestSession && r.archived.Load() {
		return "", ErrSession
	}
	return r.workspaceTestRepository.SessionProject(ctx, owner, id)
}

func (r *terminalTestRepository) ArchiveSession(context.Context, string, string, time.Time) error {
	if r.archiveErr == nil {
		r.archived.Store(true)
	}
	return r.archiveErr
}

func newTerminalTestService(provider sandbox.ProjectProvider, repo *terminalTestRepository) *Service {
	resolve := func(context.Context, string, string) (Target, error) { return Target{Provider: provider}, nil }
	return NewService(ServiceStores{Sessions: repo, Projects: repo}, resolve,
		func() string { return terminalTestID }, &Controls{}, nil, DefaultWorkspaceTimeouts())
}

type terminalTestProvider struct {
	sandbox.Provider
	t         *testing.T
	workspace *terminalTestWorkspace
	provision *terminalTestWorkspace
	acquires  int
	opens     int
}

func (p *terminalTestProvider) Acquire(_ context.Context, spec sandbox.Spec) (sandbox.Workspace, error) {
	p.t.Helper()
	p.acquires++
	p.workspace = p.provision
	return p.retained(spec)
}

func (p *terminalTestProvider) OpenProject(_ context.Context, spec sandbox.Spec) (sandbox.Workspace, error) {
	p.t.Helper()
	p.opens++
	return p.retained(spec)
}

func (p *terminalTestProvider) retained(spec sandbox.Spec) (sandbox.Workspace, error) {
	p.t.Helper()
	if spec.OwnerID != terminalTestOwner || spec.ProjectID != terminalTestProject || spec.Policy != sandbox.Shared {
		p.t.Fatalf("workspace scope = %+v", spec)
	}
	if p.workspace == nil {
		return nil, sandbox.ErrWorkspaceMissing
	}
	return p.workspace, nil
}

type terminalTestInspector struct {
	*terminalTestProvider
	inspections int
}

func (p *terminalTestInspector) InspectProject(ctx context.Context, spec sandbox.Spec,
	use func(context.Context, sandbox.Workspace) error,
) error {
	p.inspections++
	ws, err := p.retained(spec)
	if err != nil {
		return err
	}
	defer func() { _ = ws.Close(ctx) }()
	return use(ctx, ws)
}

type terminalTestWorkspace struct {
	sandbox.Workspace
	exec   func(context.Context, sandbox.Command) (sandbox.Result, error)
	closes int
}

func (w *terminalTestWorkspace) Exec(ctx context.Context, cmd sandbox.Command) (sandbox.Result, error) {
	return w.exec(ctx, cmd)
}

func (w *terminalTestWorkspace) Close(context.Context) error {
	w.closes++
	return nil
}

func assertTerminalCommand(t *testing.T, cmd sandbox.Command, name string, args ...string) {
	t.Helper()
	if cmd.Program != "sh" || len(cmd.Args) < 4+len(args) || cmd.Args[2] != name || !slices.Equal(cmd.Args[4:4+len(args)], args) {
		t.Fatalf("expected command %s with args %q", name, args)
	}
}

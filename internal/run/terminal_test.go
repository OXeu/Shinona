package run

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

const (
	terminalTestOwner, terminalTestProject = "owner", "project"
	terminalTestSession, terminalTestID    = "session", "tab"
)

func TestTerminalsInspectRetainedWorkspace(t *testing.T) {
	service, provider, _ := newTerminalTestService(t)
	tabs, err := service.Terminals(t.Context(), terminalTestOwner, terminalTestSession)
	if err != nil || tabs == nil || len(tabs) != 0 {
		t.Fatalf("list without workspace = %v, %v", tabs, err)
	}
	provider.exec = func(_ context.Context, cmd sandbox.Command) (sandbox.Result, error) {
		assertTerminalCommand(t, cmd, "terminal-list", terminalTestSession)
		return sandbox.Result{Stdout: "OK\nsecond 2 running\nfirst 1 starting\n"}, nil
	}
	tabs, err = service.Terminals(t.Context(), terminalTestOwner, terminalTestSession)
	want := []TerminalTab{{ID: "first", Number: 1}, {ID: "second", Number: 2}}
	if err != nil || !slices.Equal(tabs, want) || provider.opens.Load() != 0 || provider.inspections.Load() != 2 {
		t.Fatalf("list = %v, %v, workspace opens %d, inspections %d", tabs, err, provider.opens.Load(), provider.inspections.Load())
	}
}

func TestStartTerminalProvisionsWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name, output, cols, rows string
		size                     sandbox.TerminalSize
		want                     error
	}{
		{name: "default", output: "OK\ntab 2 starting\n", cols: "80", rows: "24"},
		{name: "explicit", output: "OK\ntab 2 running\n", cols: "120", rows: "40", size: sandbox.TerminalSize{Cols: 120, Rows: 40}},
		{name: "limit", output: "LIMIT\n", cols: "80", rows: "24", want: ErrTerminalLimit},
		{name: "unavailable", output: "UNAVAILABLE\n", cols: "80", rows: "24", want: ErrTerminalUnavailable},
		{name: "archived during create", output: "OK\ntab 2 starting\n", cols: "80", rows: "24", want: ErrSession},
		{name: "busy", want: ErrWorkspaceBusy},
		{name: "invalid", size: sandbox.TerminalSize{Cols: 80}},
	} {
		synctest.Test(t, func(t *testing.T) {
			service, provider, repo := newTerminalTestService(t)
			var commands []string
			provider.exec = func(ctx context.Context, cmd sandbox.Command) (sandbox.Result, error) {
				commands = append(commands, cmd.Args[2])
				switch cmd.Args[2] {
				case "terminal-poll":
					assertTerminalCommand(t, cmd, "terminal-poll", "session", "tab", "0")
					return terminalFrame(TerminalRunning, 2, "hi", false, 0), nil
				case "terminal-create":
					assertTerminalCommand(t, cmd, "terminal-create", "session", "tab", tc.cols, tc.rows, "8", "32")
					if d, ok := ctx.Deadline(); !ok || time.Until(d) > service.workspace.Operation {
						t.Errorf("create deadline = %v, %t", d, ok)
					}
					if errors.Is(tc.want, ErrSession) {
						if err := service.ArchiveSession(ctx, terminalTestOwner, terminalTestSession); err != nil {
							t.Error(err)
						}
					}
					return sandbox.Result{Stdout: tc.output}, nil
				default:
					return sandbox.Result{Stdout: "OK\n"}, nil
				}
			}
			if errors.Is(tc.want, ErrWorkspaceBusy) {
				release, ok := service.tryProjectChange(terminalTestOwner, terminalTestProject)
				if !ok {
					t.Fatal("could not lock project")
				}
				defer release()
			}
			tab, err := service.StartTerminal(t.Context(), terminalTestOwner, terminalTestSession, tc.size)
			synctest.Wait()
			if tc.name == "invalid" && err == nil || tc.name != "invalid" && !errors.Is(err, tc.want) ||
				(provider.acquires == 1) != (tc.output != "") {
				t.Fatalf("%s: start = %v, %v, acquires %d", tc.name, tab, err, provider.acquires)
			}
			archiveCommands := []string{"terminal-create", "terminal-close-session", "terminal-close"}
			if errors.Is(tc.want, ErrSession) && !slices.Equal(commands, archiveCommands) {
				t.Fatalf("archive during create ran %v", commands)
			}
			if err == nil {
				lookups := repo.lookups.Load()
				assertTerminalPoll(t, service, 0, TerminalPollResult{State: TerminalRunning, Offset: 2, Data: []byte("hi")})
				if tab != (TerminalTab{ID: terminalTestID, Number: 2}) || repo.lookups.Load() != lookups ||
					provider.opens.Load() != 0 || provider.inspections.Load() != 1 {
					t.Fatalf("%s: start = %+v, commands %v, lookups %d => %d", tc.name, tab, commands, lookups, repo.lookups.Load())
				}
			}
		})
	}
}

func TestStartTerminalPollsEvery20msWhileStarting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service, provider, _ := newTerminalTestService(t)
		provider.exec = func(_ context.Context, cmd sandbox.Command) (sandbox.Result, error) {
			if cmd.Args[2] == "terminal-create" {
				return sandbox.Result{Stdout: "OK\ntab 2 starting\n"}, nil
			}
			assertTerminalCommand(t, cmd, "terminal-poll", terminalTestSession, terminalTestID, "0")
			if provider.inspections.Load() == 1 {
				return terminalFrame(TerminalStarting, 0, "", false, 0), nil
			}
			return terminalFrame(TerminalRunning, 2, "hi", false, 0), nil
		}
		if _, err := service.StartTerminal(t.Context(), terminalTestOwner, terminalTestSession, sandbox.TerminalSize{}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		assertTerminalPoll(t, service, 0, TerminalPollResult{State: TerminalStarting})

		time.Sleep(20*time.Millisecond - time.Nanosecond)
		synctest.Wait()
		if got := provider.inspections.Load(); got != 1 {
			t.Fatalf("sandbox polls before 20ms = %d, want 1", got)
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		assertTerminalPoll(t, service, 0, TerminalPollResult{State: TerminalRunning, Offset: 2, Data: []byte("hi")})
	})
}

func TestPollTerminalReadsOnlyMemory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		service, provider, repo := newTerminalTestService(t)
		repo.projects[sessionKey{terminalTestOwner, "other"}] = terminalTestProject
		provider.exec = func(ctx context.Context, cmd sandbox.Command) (sandbox.Result, error) {
			if cmd.Args[2] == "terminal-list" {
				return sandbox.Result{Stdout: "OK\n"}, nil
			}
			assertTerminalCommand(t, cmd, "terminal-poll", terminalTestSession, terminalTestID, "16",
				strconv.Itoa(sandbox.TerminalPollChunkSize), "0")
			select {
			case <-release:
				return terminalFrame(TerminalRunning, 20, "hi", false, 1), nil
			case <-ctx.Done():
				return sandbox.Result{}, ctx.Err()
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		cold, err := service.PollTerminal(ctx, terminalTestOwner, terminalTestSession, terminalTestID, 16)
		cancel()
		if err != nil || cold.State != TerminalStarting || cold.Offset != 16 {
			t.Fatalf("cold poll = %+v, %v", cold, err)
		}
		synctest.Wait()
		if _, err := service.Terminals(t.Context(), terminalTestOwner, "other"); err != nil {
			t.Fatalf("list in another session during an in-flight poll: %v", err)
		}
		assertTerminalPoll(t, service, 16, TerminalPollResult{State: TerminalStarting, Offset: 16})
		close(release)
		synctest.Wait()
		for range 100 {
			assertTerminalPoll(t, service, 16, TerminalPollResult{State: TerminalRunning, Offset: 20, Data: []byte("hi"), Truncated: true})
			assertTerminalPoll(t, service, 19, TerminalPollResult{State: TerminalRunning, Offset: 20, Data: []byte("i")})
			assertTerminalPoll(t, service, 21, TerminalPollResult{State: TerminalRunning, Offset: 21})
		}
		if provider.inspections.Load() != 2 || provider.opens.Load() != 0 || repo.lookups.Load() != 5 {
			t.Fatalf("warm polls performed I/O, inspections %d, opens %d, lookups %d",
				provider.inspections.Load(), provider.opens.Load(), repo.lookups.Load())
		}
		if _, err := service.PollTerminal(t.Context(), "other", terminalTestSession, terminalTestID, 16); !errors.Is(err, ErrSession) {
			t.Fatalf("different owner poll = %v", err)
		}
	})
}

func TestPollTerminalDrainsAndTrimsHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const chunk = sandbox.TerminalPollChunkSize
		const frames = sandbox.TerminalHistorySize/chunk + 1
		var calls atomic.Int32
		service, provider, _ := newTerminalTestService(t)
		provider.exec = func(_ context.Context, cmd sandbox.Command) (sandbox.Result, error) {
			call := int(calls.Add(1))
			assertTerminalCommand(t, cmd, "terminal-poll", terminalTestSession, terminalTestID, strconv.Itoa((call-1)*chunk))
			data := strings.Repeat(strconv.Itoa(call), chunk)
			return terminalFrame(TerminalExited, uint64(call*chunk), data, call < frames, 0), nil
		}
		assertTerminalPoll(t, service, 0, TerminalPollResult{State: TerminalStarting})
		synctest.Wait()
		assertTerminalPoll(t, service, 0, TerminalPollResult{
			State: TerminalExited, Offset: 2 * chunk, Data: []byte(strings.Repeat("2", chunk)), More: true, Truncated: true,
		})
		assertTerminalPoll(t, service, frames*chunk-1, TerminalPollResult{State: TerminalExited, Offset: frames * chunk, Data: []byte("9")})
		time.Sleep(59 * time.Second)
		assertTerminalPoll(t, service, frames*chunk, TerminalPollResult{State: TerminalExited, Offset: frames * chunk})
		if got := calls.Load(); got != frames {
			t.Fatalf("polls = %d, want %d", got, frames)
		}
	})
}

func TestTerminalInputAndResizeWakePoller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service, provider, _ := newTerminalTestService(t)
		var pollCalls int
		provider.exec = func(_ context.Context, cmd sandbox.Command) (sandbox.Result, error) {
			switch cmd.Args[2] {
			case "terminal-input":
				assertTerminalCommand(t, cmd, "terminal-input", "session", "tab", "0", "32768", "40", "AP8=")
				return terminalFrame(TerminalRunning, 2, "hi", false, 0), nil
			case "terminal-resize":
				assertTerminalCommand(t, cmd, "terminal-resize", "session", "tab", "100", "50")
				return sandbox.Result{Stdout: "OK\n"}, nil
			default:
				pollCalls++
				offsets := []string{"0", "2", "3"}
				assertTerminalCommand(t, cmd, "terminal-poll", "session", "tab", offsets[pollCalls-1])
				return []sandbox.Result{
					terminalFrame(TerminalRunning, 1, "h", false, 0),
					terminalFrame(TerminalRunning, 3, "!", false, 0),
					terminalFrame(TerminalExited, 4, "\n", false, 0),
				}[pollCalls-1], nil
			}
		}
		assertTerminalPoll(t, service, 0, TerminalPollResult{State: TerminalStarting})
		synctest.Wait()
		var offset uint64
		got, err := service.TerminalInput(t.Context(), terminalTestOwner, terminalTestSession, terminalTestID, []byte{0, 255}, &offset)
		if err != nil || got.Offset != 2 || string(got.Data) != "hi" {
			t.Fatalf("input = %+v, %v", got, err)
		}
		synctest.Wait()
		assertTerminalPoll(t, service, 0, TerminalPollResult{State: TerminalRunning, Offset: 3, Data: []byte("hi!")})
		if err := service.ResizeTerminal(t.Context(), terminalTestOwner, terminalTestSession, terminalTestID,
			sandbox.TerminalSize{Cols: 100, Rows: 50}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		assertTerminalPoll(t, service, 2, TerminalPollResult{State: TerminalExited, Offset: 4, Data: []byte("!\n")})
	})
}

func TestTerminalOperationErrors(t *testing.T) {
	for _, output := range []string{"", "NOT_FOUND\n", "UNAVAILABLE\n"} {
		synctest.Test(t, func(t *testing.T) {
			service, provider, _ := newTerminalTestService(t)
			want := ErrTerminalNotFound
			if output == "UNAVAILABLE\n" {
				want = ErrTerminalUnavailable
			}
			if output != "" {
				provider.exec = func(context.Context, sandbox.Command) (sandbox.Result, error) {
					return sandbox.Result{Stdout: output}, nil
				}
			}
			ctx, owner, session, id := t.Context(), terminalTestOwner, terminalTestSession, terminalTestID
			assertTerminalPoll(t, service, 0, TerminalPollResult{State: TerminalStarting})
			synctest.Wait()
			_, pollErr := service.PollTerminal(ctx, owner, session, id, 0)
			_, inputErr := service.TerminalInput(ctx, owner, session, id, []byte("x"), nil)
			resizeErr := service.ResizeTerminal(ctx, owner, session, id, sandbox.TerminalSize{Cols: 80, Rows: 24})
			stopErr := service.StopTerminal(ctx, owner, session, id)
			for _, err := range []error{pollErr, inputErr, resizeErr, stopErr} {
				if !errors.Is(err, want) {
					t.Errorf("error for %q = %v, want %v", output, err, want)
				}
			}
		})
	}
}

func TestTerminalWorkerStops(t *testing.T) {
	for _, name := range []string{"stop", "archive", "project cleanup", "account deletion", "shutdown", "idle"} {
		synctest.Test(t, func(t *testing.T) {
			service, provider, repo := newTerminalTestService(t)
			cancelled := false
			provider.exec = func(ctx context.Context, cmd sandbox.Command) (sandbox.Result, error) {
				switch cmd.Args[2] {
				case "terminal-poll":
					if name == "idle" {
						return terminalFrame(TerminalRunning, 0, "", false, 0), nil
					}
					<-ctx.Done()
					cancelled = true
					return sandbox.Result{}, ctx.Err()
				case "terminal-close-session":
					assertTerminalCommand(t, cmd, "terminal-close-session", terminalTestSession)
					if d, ok := ctx.Deadline(); !repo.archived.Load() || !ok || time.Until(d) > service.workspace.Cleanup {
						t.Errorf("archive cleanup before commit or with wrong deadline: %v, %t", d, ok)
					}
				}
				return sandbox.Result{Stdout: "OK\n"}, nil
			}
			ctx, owner, session, id := t.Context(), terminalTestOwner, terminalTestSession, terminalTestID
			assertTerminalPoll(t, service, 0, TerminalPollResult{State: TerminalStarting})
			synctest.Wait()
			var err error
			switch name {
			case "stop":
				err = service.StopTerminal(ctx, owner, session, id)
			case "archive":
				err = service.ArchiveSession(ctx, owner, session)
			case "project cleanup":
				service.closeProjectTerminals(ctx, owner, terminalTestProject)
			case "account deletion":
				service.AccountDeleted(owner)
			case "shutdown":
				err = service.CloseTerminals(ctx)
			case "idle":
				time.Sleep(31 * time.Second)
			}
			synctest.Wait()
			cache := &service.terminalCache
			if err != nil || name != "idle" && !cancelled || len(cache.entries) != 0 || len(cache.workers) != 0 {
				t.Fatalf("%s: close = %v, cancelled = %t, entries %d, workers %d", name, err, cancelled, len(cache.entries), len(cache.workers))
			}
		})
	}
}

func assertTerminalPoll(t *testing.T, service *Service, offset uint64, want TerminalPollResult) {
	t.Helper()
	got, err := service.PollTerminal(t.Context(), terminalTestOwner, terminalTestSession, terminalTestID, offset)
	if err != nil || got.State != want.State || got.Offset != want.Offset || got.More != want.More ||
		got.Truncated != want.Truncated || !slices.Equal(got.Data, want.Data) {
		t.Fatalf("offset %d: poll = %s/%d/%d/%t/%t, want %s/%d/%d/%t/%t, err %v",
			offset, got.State, got.Offset, len(got.Data), got.More, got.Truncated,
			want.State, want.Offset, len(want.Data), want.More, want.Truncated, err)
	}
}

func terminalFrame(state TerminalState, end uint64, data string, more bool, truncated int) sandbox.Result {
	moreFlag := 0
	if more {
		moreFlag = 1
	}
	return sandbox.Result{Stdout: fmt.Sprintf("OK %s %d %d %d\n%s\n",
		state, end, moreFlag, truncated, base64.StdEncoding.EncodeToString([]byte(data)))}
}

type terminalTestRepository struct {
	workspaceTestRepository
	archived atomic.Bool
	lookups  atomic.Int32
}

func (r *terminalTestRepository) SessionProject(ctx context.Context, owner, id string) (string, error) {
	r.lookups.Add(1)
	if id == terminalTestSession && r.archived.Load() {
		return "", ErrSession
	}
	return r.workspaceTestRepository.SessionProject(ctx, owner, id)
}

func (r *terminalTestRepository) ArchiveSession(context.Context, string, string, time.Time) error {
	r.archived.Store(true)
	return nil
}

func newTerminalTestService(t *testing.T) (*Service, *terminalTestProvider, *terminalTestRepository) {
	provider := &terminalTestProvider{t: t}
	repo := &terminalTestRepository{workspaceTestRepository: workspaceTestRepository{
		projects: map[sessionKey]string{{terminalTestOwner, terminalTestSession}: terminalTestProject},
	}}
	resolve := func(context.Context, string, string) (Target, error) { return Target{Provider: provider}, nil }
	control := controlCalls{account: func(context.Context, string, time.Time) error { return nil }}
	service := NewService(ServiceStores{Sessions: repo, Projects: repo, RunControl: control}, resolve,
		func() string { return terminalTestID }, &Controls{}, nil, DefaultWorkspaceTimeouts())
	t.Cleanup(func() { _ = service.CloseTerminals(context.Background()) })
	return service, provider, repo
}

type terminalTestProvider struct {
	sandbox.Provider
	stubWorkspace
	t           *testing.T
	exec        func(context.Context, sandbox.Command) (sandbox.Result, error)
	acquires    int
	opens       atomic.Int32
	inspections atomic.Int32
}

func (p *terminalTestProvider) Acquire(_ context.Context, spec sandbox.Spec) (sandbox.Workspace, error) {
	p.acquires++
	return p.retained(spec)
}

func (p *terminalTestProvider) OpenProject(_ context.Context, spec sandbox.Spec) (sandbox.Workspace, error) {
	p.opens.Add(1)
	return p.retained(spec)
}

func (p *terminalTestProvider) InspectProject(ctx context.Context, spec sandbox.Spec,
	use func(context.Context, sandbox.Workspace) error,
) error {
	p.inspections.Add(1)
	ws, err := p.retained(spec)
	if err != nil {
		return err
	}
	return use(ctx, ws)
}

func (p *terminalTestProvider) retained(spec sandbox.Spec) (sandbox.Workspace, error) {
	if spec.OwnerID != terminalTestOwner || spec.ProjectID != terminalTestProject || spec.Policy != sandbox.Shared {
		p.t.Errorf("workspace scope = %+v", spec)
	}
	if p.exec != nil {
		return p, nil
	}
	return nil, sandbox.ErrWorkspaceMissing
}

func (p *terminalTestProvider) Exec(ctx context.Context, cmd sandbox.Command) (sandbox.Result, error) {
	return p.exec(ctx, cmd)
}

func assertTerminalCommand(t *testing.T, cmd sandbox.Command, name string, args ...string) {
	t.Helper()
	if cmd.Program != "sh" || len(cmd.Args) < 4+len(args) || cmd.Args[2] != name || !slices.Equal(cmd.Args[4:4+len(args)], args) {
		t.Errorf("expected command %s with args %q", name, args)
	}
}

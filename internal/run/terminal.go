package run

import (
	"context"
	"errors"
	"time"

	"github.com/OXeu/shinona/internal/sandbox"
)

const (
	terminalsPerSession = 8
	terminalsPerSandbox = 32
	terminalInputWait   = 40 * time.Millisecond
)

var (
	ErrTerminalUnavailable = errors.New("terminal is unavailable for this workspace")
	ErrTerminalNotFound    = errors.New("terminal does not exist in this conversation")
	ErrTerminalLimit       = errors.New("terminal limit reached")
)

type TerminalTab struct {
	ID     string `json:"id"`
	Number int    `json:"number"`
}

type TerminalState = sandbox.TerminalState

const (
	TerminalStarting = sandbox.TerminalStarting
	TerminalRunning  = sandbox.TerminalRunning
	TerminalExited   = sandbox.TerminalExited
	TerminalFailed   = sandbox.TerminalFailed
)

type TerminalPollResult struct {
	State     TerminalState
	Offset    uint64
	Data      []byte
	More      bool
	Truncated bool
}

func (s *Service) Terminals(ctx context.Context, owner, sessionID string) ([]TerminalTab, error) {
	var tabs []TerminalTab
	err := s.withExistingTerminalWorkspace(ctx, owner, sessionID, true, func(ctx context.Context, _ string, ws sandbox.Workspace) error {
		info, err := sandbox.ListSandboxTerminals(ctx, ws, sessionID)
		if err != nil {
			return err
		}
		tabs = make([]TerminalTab, len(info))
		for i, terminal := range info {
			tabs[i] = TerminalTab{ID: terminal.ID, Number: terminal.Number}
		}
		return nil
	})
	if errors.Is(err, sandbox.ErrWorkspaceMissing) {
		return []TerminalTab{}, nil
	}
	return tabs, terminalError(err)
}

func (s *Service) StartTerminal(ctx context.Context, owner, sessionID string, size sandbox.TerminalSize) (TerminalTab, error) {
	size, valid := size.DefaultOrValid()
	if !valid {
		return TerminalTab{}, errors.New("invalid terminal size")
	}
	cache := &s.terminalCache
	revision := cache.beginLookup(owner)
	defer cache.endLookup(owner)
	ctx, cancel := context.WithTimeout(ctx, s.workspace.Operation)
	defer cancel()
	spec, release, err := lockSessionProject(ctx, s.stores.Sessions, owner, sessionID, s.lockTerminalProject)
	if err != nil {
		return TerminalTab{}, err
	}
	defer release()
	spec, target, err := projectTarget(ctx, s.stores.Projects, s.resolve, spec, "", true)
	if err != nil {
		return TerminalTab{}, err
	}
	provider, ok := target.Provider.(sandbox.ProjectProvider)
	if !ok {
		return TerminalTab{}, ErrTerminalUnavailable
	}
	spec.RunID = s.newID()
	ws, err := provider.Acquire(ctx, spec)
	if err != nil {
		return TerminalTab{}, terminalError(err)
	}
	defer s.releaseTerminalWorkspace(ctx, ws)
	info, err := sandbox.CreateSandboxTerminal(ctx, ws, sandbox.TerminalCreateOptions{
		ID: spec.RunID, Session: sessionID, Size: size, MaxPerSession: terminalsPerSession, MaxPerSandbox: terminalsPerSandbox,
	})
	if err != nil {
		return TerminalTab{}, terminalError(err)
	}
	if err := s.checkTerminalSession(ctx, ws, spec); err != nil {
		return TerminalTab{}, err
	}
	cache.mu.Lock()
	if !cache.closed && cache.revisions[owner].generation == revision {
		entry := cache.findOrCreate(terminalKey{owner, sessionID, info.ID}, spec.ProjectID, 0)
		if !entry.synced {
			entry.state = info.State
		}
		s.startTerminalWorker(entry)
	}
	cache.mu.Unlock()
	return TerminalTab{ID: info.ID, Number: info.Number}, nil
}

// An archive can finish while the provider is starting a terminal. If its
// cleanup ran before the terminal appeared, remove the newly created terminal.
func (s *Service) checkTerminalSession(ctx context.Context, ws sandbox.Workspace, spec sandbox.Spec) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.workspace.Cleanup)
	defer cancel()
	_, err := s.stores.Sessions.SessionProject(ctx, spec.OwnerID, spec.SessionID)
	if !errors.Is(err, ErrSession) {
		if err != nil {
			s.log().Debug("check terminal session after creation", "session", spec.SessionID, "error", err)
		}
		return nil
	}
	if closeErr := sandbox.CloseSandboxTerminal(ctx, ws, spec.SessionID, spec.RunID); closeErr != nil &&
		!errors.Is(closeErr, sandbox.ErrTerminalNotFound) {
		s.log().Debug("close archived terminal", "session", spec.SessionID, "error", closeErr)
	}
	return err
}

func (s *Service) pollSandboxTerminal(ctx context.Context, entry *cachedTerminal, offset uint64) (TerminalPollResult, error) {
	var result sandbox.TerminalPollResult
	err := s.withExistingTerminalWorkspace(ctx, entry.owner, entry.sessionID, true,
		func(ctx context.Context, projectID string, ws sandbox.Workspace) error {
			if projectID != entry.projectID {
				return ErrTerminalNotFound
			}
			var err error
			result, err = sandbox.PollSandboxTerminal(ctx, ws, entry.sessionID, entry.terminalID, offset, sandbox.TerminalPollChunkSize)
			return err
		})
	return TerminalPollResult(result), terminalError(err)
}

func (s *Service) TerminalInput(
	ctx context.Context, owner, sessionID, terminalID string, data []byte, offset *uint64,
) (TerminalPollResult, error) {
	revision := s.terminalCache.beginLookup(owner)
	defer s.terminalCache.endLookup(owner)
	var result sandbox.TerminalPollResult
	var projectID string
	err := s.withExistingTerminalWorkspace(ctx, owner, sessionID, false,
		func(ctx context.Context, project string, ws sandbox.Workspace) error {
			projectID = project
			var err error
			result, err = sandbox.InputSandboxTerminal(ctx, ws, sessionID, terminalID, data, offset, terminalInputWait,
				sandbox.TerminalPollChunkSize)
			return err
		})
	if err == nil {
		s.cacheTerminalInput(terminalKey{owner, sessionID, terminalID}, projectID, offset, TerminalPollResult(result), revision)
	}
	return TerminalPollResult(result), terminalError(err)
}

func (s *Service) cacheTerminalInput(key terminalKey, projectID string, offset *uint64, result TerminalPollResult, revision uint64) {
	cache := &s.terminalCache
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.closed || cache.revisions[key.owner].generation != revision {
		return
	}
	entry := cache.entries[key]
	if entry != nil && entry.projectID != projectID {
		cache.evict(key, entry)
		entry = nil
	}
	if offset != nil {
		entry = cache.findOrCreate(key, projectID, *offset)
		if !entry.synced || result.Offset >= entry.endOffset() {
			entry.inputRevision++
			entry.err = nil
			entry.merge(result)
			if !entry.settledAt.IsZero() && entry.cancel != nil {
				entry.cancel()
			}
		}
	}
	if entry != nil {
		entry.lastPoll = time.Now()
		if entry.cancel == nil {
			s.startTerminalWorker(entry)
		} else {
			entry.signal()
		}
	}
}

func (s *Service) ResizeTerminal(ctx context.Context, owner, sessionID, terminalID string, size sandbox.TerminalSize) error {
	err := s.withExistingTerminalWorkspace(ctx, owner, sessionID, false,
		func(ctx context.Context, _ string, ws sandbox.Workspace) error {
			return sandbox.ResizeSandboxTerminal(ctx, ws, sessionID, terminalID, size)
		})
	if err == nil {
		cache := &s.terminalCache
		cache.mu.Lock()
		if entry := cache.entries[terminalKey{owner, sessionID, terminalID}]; entry != nil {
			entry.signal()
		}
		cache.mu.Unlock()
	}
	return terminalError(err)
}

func (s *Service) StopTerminal(ctx context.Context, owner, sessionID, terminalID string) error {
	key := terminalKey{owner, sessionID, terminalID}
	match := func(entry *cachedTerminal) bool { return entry.terminalKey == key }
	s.terminalCache.evictMatching(owner, match)
	defer s.terminalCache.evictMatching(owner, match)
	err := s.withExistingTerminalWorkspace(ctx, owner, sessionID, false,
		func(ctx context.Context, _ string, ws sandbox.Workspace) error {
			return sandbox.CloseSandboxTerminal(ctx, ws, sessionID, terminalID)
		})
	return terminalError(err)
}

func (s *Service) lockTerminalProject(key sandbox.ProjectKey) (func(), error) {
	if release, ok := s.projectChanges.TryAcquire(key, true); ok {
		return release, nil
	}
	return nil, ErrWorkspaceBusy
}

func (s *Service) withExistingTerminalWorkspace(ctx context.Context, owner, sessionID string, readOnly bool,
	use func(context.Context, string, sandbox.Workspace) error,
) error {
	ctx, cancel := context.WithTimeout(ctx, s.workspace.Operation)
	defer cancel()
	spec, release, err := lockSessionProject(ctx, s.stores.Sessions, owner, sessionID, s.lockTerminalProject)
	if err != nil {
		return err
	}
	defer release()
	return s.useTerminalWorkspace(ctx, spec, readOnly, func(ctx context.Context, ws sandbox.Workspace) error {
		return use(ctx, spec.ProjectID, ws)
	})
}

func (s *Service) useTerminalWorkspace(ctx context.Context, spec sandbox.Spec, readOnly bool,
	use func(context.Context, sandbox.Workspace) error,
) error {
	spec, target, err := projectTarget(ctx, s.stores.Projects, s.resolve, spec, "", false)
	if err != nil {
		return err
	}
	spec.RunID = s.newID()
	// InspectProject may retry the callback after a transport failure.
	if inspector, ok := target.Provider.(sandbox.ProjectInspector); readOnly && ok {
		return inspector.InspectProject(ctx, spec, use)
	}
	provider, ok := target.Provider.(sandbox.ProjectProvider)
	if !ok {
		return ErrTerminalUnavailable
	}
	ws, err := provider.OpenProject(ctx, spec)
	if err != nil {
		return err
	}
	defer s.releaseTerminalWorkspace(ctx, ws)
	return use(ctx, ws)
}

func (s *Service) releaseTerminalWorkspace(ctx context.Context, ws sandbox.Workspace) {
	_ = s.workspace.closeResource(context.WithoutCancel(ctx), s.log(), ws.Close)
}

// CloseSessionTerminals cleans up an archived or deleted session using its former project.
func (s *Service) CloseSessionTerminals(ctx context.Context, owner, projectID, sessionID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.workspace.Cleanup)
	defer cancel()
	s.evictSessionTerminals(owner, sessionID)
	spec := sandbox.Spec{OwnerID: owner, ProjectID: projectID, SessionID: sessionID, Policy: sandbox.Shared}
	release, err := s.lockTerminalProject(spec.ProjectKey())
	if err != nil {
		s.log().Debug("close session terminals", "session", sessionID, "error", err)
		return
	}
	defer release()
	err = s.useTerminalWorkspace(ctx, spec, false, func(ctx context.Context, ws sandbox.Workspace) error {
		return sandbox.CloseSessionTerminals(ctx, ws, sessionID)
	})
	if err != nil && !errors.Is(err, sandbox.ErrWorkspaceMissing) {
		s.log().Debug("close session terminals", "session", sessionID, "error", err)
	}
}

func (s *Service) evictSessionTerminals(owner, sessionID string) {
	s.terminalCache.evictMatching(owner, func(entry *cachedTerminal) bool {
		return entry.sessionID == sessionID
	})
}

// The sandbox change already holds the exclusive project lock.
func (s *Service) closeProjectTerminals(ctx context.Context, owner, projectID string) {
	s.terminalCache.evictMatching(owner, func(entry *cachedTerminal) bool {
		return entry.projectID == projectID
	})
	ctx, cancel := context.WithTimeout(ctx, s.workspace.Cleanup)
	defer cancel()
	spec := sandbox.Spec{OwnerID: owner, ProjectID: projectID, Policy: sandbox.Shared}
	err := s.useTerminalWorkspace(ctx, spec, false, sandbox.CloseAllSandboxTerminals)
	if err != nil && !errors.Is(err, sandbox.ErrWorkspaceMissing) {
		s.log().Debug("close project terminals", "project", projectID, "error", err)
	}
}

func terminalError(err error) error {
	switch {
	case errors.Is(err, sandbox.ErrWorkspaceMissing), errors.Is(err, sandbox.ErrTerminalNotFound):
		return ErrTerminalNotFound
	case errors.Is(err, sandbox.ErrTerminalUnavailable):
		return ErrTerminalUnavailable
	case errors.Is(err, sandbox.ErrTerminalLimit):
		return ErrTerminalLimit
	default:
		return err
	}
}

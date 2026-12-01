// Package a2a connects Pin Agents over the Agent2Agent JSON-RPC protocol.
package a2a

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/OXeu/shinona/internal/adapter/httpclient"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

const (
	defaultTimeout      = 60 * time.Second
	defaultAsyncTimeout = 30 * time.Minute
	defaultMaxHops      = 6
	taskWriteTimeout    = 5 * time.Second

	agentPath = "/api/pin-agents/"
	cardPath  = "/agent-card.json"
	rpcPath   = "/a2a"
)

type TurnRunner interface {
	SubmitSystem(ctx context.Context, owner, sessionID, text string, system run.SystemMessage, options run.Options) (run.Run, error)
	WaitRun(ctx context.Context, owner, sessionID, runID string) (run.Run, error)
	ActiveTurnPathHops(ctx context.Context, owner, sessionID string) ([]string, error)
	Stop(ctx context.Context, owner, sessionID, runID string) error
}

var _ TurnRunner = (*run.Service)(nil)

type AgentByTokenLookup interface {
	GetPinAgentByA2ATokenHash(ctx context.Context, id, tokenHash string) (pinagent.Agent, error)
}

type Service struct {
	Agents  pinagent.AgentStore
	Peers   pinagent.PeerStore
	Tasks   pinagent.TaskStore
	Runner  TurnRunner
	Targets pinagent.TargetStore // Defaults to the target store implemented by Agents.

	// AgentLookup defaults to the token lookup implemented by Agents.
	AgentLookup           AgentByTokenLookup
	Origin                func() string
	HTTPClient            *http.Client
	AllowPrivateEndpoints bool
	Timeout               time.Duration
	AsyncTimeout          time.Duration
	MaxHops               int
	Lifetime              context.Context
	Logger                *slog.Logger

	watchMu     sync.Mutex
	closed      bool
	watchers    sync.WaitGroup
	watching    sync.Map
	taskChanges sync.Map
}

func (s *Service) AccessURLs(pinAgentID string) (cardURL, endpointURL string) {
	return accessURLs(s.origin(), pinAgentID)
}

func accessURLs(origin, id string) (cardURL, endpointURL string) {
	base := strings.TrimRight(origin, "/") + agentPath + url.PathEscape(id)
	return base + cardPath, base + rpcPath
}

func (s *Service) origin() string {
	if s.Origin == nil {
		return ""
	}
	return s.Origin()
}

func (s *Service) timeout() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return defaultTimeout
}

func (s *Service) asyncTimeout() time.Duration {
	if s.AsyncTimeout > 0 {
		return s.AsyncTimeout
	}
	return defaultAsyncTimeout
}

func (s *Service) maxHops() int {
	if s.MaxHops > 0 {
		return s.MaxHops
	}
	return defaultMaxHops
}

func (s *Service) lifetime() context.Context {
	if s.Lifetime == nil {
		return context.Background()
	}
	return s.Lifetime
}

func (s *Service) logger() *slog.Logger {
	if s.Logger == nil {
		return slog.Default()
	}
	return s.Logger
}

// Wait closes watcher admission and waits for existing watchers to finish.
// Cancel Lifetime before calling Wait to interrupt outstanding waits.
func (s *Service) Wait() {
	s.watchMu.Lock()
	s.closed = true
	s.watchMu.Unlock()
	s.watchers.Wait()
}

// watchTask reports whether a watcher covers the task, including an existing watcher.
func (s *Service) watchTask(id string, deadline time.Time, work func(context.Context)) bool {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	if _, exists := s.watching.Load(id); exists {
		return true
	}
	if s.closed || s.lifetime().Err() != nil {
		return false
	}
	s.watching.Store(id, struct{}{})
	s.watchers.Go(func() {
		defer s.watching.Delete(id)
		ctx, cancel := context.WithDeadline(s.lifetime(), deadline)
		defer cancel()
		work(ctx)
	})
	return true
}

// lockTask serializes transitions for one task, including its linked stop.
func (s *Service) lockTask(ctx context.Context, id string) (func(), error) {
	done := make(chan struct{})
	for ctx.Err() == nil {
		current, loaded := s.taskChanges.LoadOrStore(id, done)
		if !loaded {
			return func() {
				s.taskChanges.Delete(id)
				close(done)
			}, nil
		}
		select {
		case <-ctx.Done():
		case <-current.(chan struct{}):
		}
	}
	return nil, ctx.Err()
}

var publicClient = httpclient.Public()
var loopbackClient = &http.Client{Transport: httpclient.PublicTransport(defaultTimeout, true)}

func (s *Service) client() *http.Client {
	client := s.HTTPClient
	if client == nil {
		client = publicClient
		if s.AllowPrivateEndpoints {
			client = loopbackClient
		}
	}
	copy := *client
	copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &copy
}

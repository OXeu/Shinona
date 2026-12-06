// Package chatops bridges Pin Agent turns to messaging providers.
package chatops

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/OXeu/shinona/internal/keylock"
	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

type AgentLookup interface {
	GetPinAgent(ctx context.Context, owner, id string) (pinagent.Agent, error)
}

type TurnRunner interface {
	SubmitSystem(ctx context.Context, owner, sessionID, text string, system run.SystemMessage, options run.Options) (run.Run, error)
	WaitRun(ctx context.Context, owner, sessionID, runID string) (run.Run, error)
}

var _ TurnRunner = (*run.Service)(nil)

type Service struct {
	Agents                AgentLookup
	Channels              pinagent.ChatOpsStore
	Runner                TurnRunner
	Origin                func() string
	EnableLongPoll        bool
	AllowPrivateEndpoints bool
	AllowPrivateForOwner  func(context.Context, string) bool
	TelegramBaseURL       string
	FeishuBaseURL         string
	SlackBaseURL          string
	// Lifetime governs reply delivery. Cancel it before shutdown to interrupt outstanding waits.
	Lifetime context.Context
	Now      func() time.Time
	Logger   *slog.Logger

	// Offset writes and channel edits both update the channel row.
	mutations keylock.Locks[string]
	polls     keylock.Locks[string]

	clientOnce    sync.Once
	publicClient  *http.Client
	privateClient *http.Client

	watchMu  sync.Mutex
	closed   bool
	watchers sync.WaitGroup
}

func (s *Service) List(ctx context.Context, owner, pinAgentID string) ([]pinagent.ChatOpsChannel, error) {
	return s.Channels.ListChatOpsChannels(ctx, owner, pinAgentID)
}

func (s *Service) Get(ctx context.Context, owner, pinAgentID, id string) (pinagent.ChatOpsChannel, error) {
	ch, err := s.Channels.GetChatOpsChannel(ctx, owner, id)
	if err != nil {
		return pinagent.ChatOpsChannel{}, err
	}
	if ch.PinAgentID != pinAgentID {
		return pinagent.ChatOpsChannel{}, pinagent.ErrNotFound
	}
	return ch, nil
}

func (s *Service) Create(ctx context.Context, owner, pinAgentID string, input CreateInput) (IssuedChannel, error) {
	if _, err := s.Agents.GetPinAgent(ctx, owner, pinAgentID); err != nil {
		return IssuedChannel{}, err
	}
	ch := pinagent.ChatOpsChannel{ID: uuid.New().String(), OwnerID: owner, PinAgentID: pinAgentID, Enabled: true}
	if err := configure(&ch, input.patch()); err != nil {
		return IssuedChannel{}, err
	}
	token, hash := pinagent.GenerateToken("cho_")
	ch.TokenHash = hash
	ch, err := s.Channels.CreateChatOpsChannel(ctx, ch)
	if err != nil {
		return IssuedChannel{}, err
	}
	return s.issued(ch, token), nil
}

func (s *Service) Update(ctx context.Context, owner, pinAgentID, id string, input UpdateInput) (pinagent.ChatOpsChannel, error) {
	release, err := s.mutations.Acquire(ctx, id, false)
	if err != nil {
		return pinagent.ChatOpsChannel{}, err
	}
	defer release()
	ch, err := s.Get(ctx, owner, pinAgentID, id)
	if err != nil {
		return pinagent.ChatOpsChannel{}, err
	}
	if err := configure(&ch, input); err != nil {
		return pinagent.ChatOpsChannel{}, err
	}
	return s.Channels.UpdateChatOpsChannel(ctx, ch)
}

func (s *Service) RotateToken(ctx context.Context, owner, pinAgentID, id string) (IssuedChannel, error) {
	if _, err := s.Get(ctx, owner, pinAgentID, id); err != nil {
		return IssuedChannel{}, err
	}
	token, hash := pinagent.GenerateToken("cho_")
	ch, err := s.Channels.RotateChatOpsToken(ctx, owner, id, hash)
	if err != nil {
		return IssuedChannel{}, err
	}
	return s.issued(ch, token), nil
}

func (s *Service) Delete(ctx context.Context, owner, pinAgentID, id string) error {
	release, err := s.mutations.Acquire(ctx, id, false)
	if err != nil {
		return err
	}
	defer release()
	if _, err := s.Get(ctx, owner, pinAgentID, id); err != nil {
		return err
	}
	return s.Channels.DeleteChatOpsChannel(ctx, owner, id)
}

func (s *Service) issued(ch pinagent.ChatOpsChannel, token string) IssuedChannel {
	var origin string
	if s.Origin != nil {
		origin = strings.TrimRight(s.Origin(), "/")
	}
	return IssuedChannel{Channel: ch, CallbackURL: origin + hookPath + token}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) logger() *slog.Logger {
	return cmp.Or(s.Logger, slog.Default())
}

func (s *Service) admitTurn() bool {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	if s.closed || s.lifetime().Err() != nil {
		return false
	}
	s.watchers.Add(1)
	return true
}

func (s *Service) lifetime() context.Context {
	if s.Lifetime != nil {
		return s.Lifetime
	}
	return context.Background()
}

// Wait closes admission and drains turn submissions and reply delivery.
func (s *Service) Wait() {
	s.watchMu.Lock()
	s.closed = true
	s.watchMu.Unlock()
	s.watchers.Wait()
}

func (s *Service) allowsPrivate(ctx context.Context, owner string) bool {
	return s.AllowPrivateEndpoints || (owner != "" && s.AllowPrivateForOwner != nil && s.AllowPrivateForOwner(ctx, owner))
}

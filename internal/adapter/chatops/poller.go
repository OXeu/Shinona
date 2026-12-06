package chatops

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/OXeu/shinona/internal/pinagent"
)

// Serve polls enabled Telegram channels until ctx is canceled.
func (s *Service) Serve(ctx context.Context) {
	if !s.EnableLongPoll {
		<-ctx.Done()
		return
	}
	var workers sync.WaitGroup
	defer workers.Wait()
	ticks := time.Tick(time.Second)
	for ctx.Err() == nil {
		s.pollChannels(ctx, &workers)
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
	}
}

func (s *Service) pollChannels(ctx context.Context, workers *sync.WaitGroup) {
	channels, err := s.Channels.ListEnabledLongPollChatOps(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.logger().WarnContext(ctx, "list ChatOps polling channels", "error", err)
		}
		return
	}
	for _, ch := range channels {
		if !canPoll(ch) {
			continue
		}
		release, ok := s.polls.TryAcquire(ch.ID, false)
		if !ok {
			continue
		}
		workers.Go(func() {
			defer release()
			if err := s.pollTelegram(ctx, ch); err != nil && ctx.Err() == nil {
				s.logger().WarnContext(ctx, "poll Telegram updates", "channel_id", ch.ID, "error", err)
			}
		})
	}
}

func canPoll(ch pinagent.ChatOpsChannel) bool {
	return ch.Enabled && ch.Provider == telegram && ch.TransportMode == longPoll && ch.BotToken != ""
}

func (s *Service) pollTelegram(ctx context.Context, ch pinagent.ChatOpsChannel) error {
	// A sweep can list a channel just before its previous worker saves the new offset.
	ch, err := s.Get(ctx, ch.OwnerID, ch.PinAgentID, ch.ID)
	if err != nil || !canPoll(ch) {
		return err
	}
	query := url.Values{"offset": {strconv.FormatInt(ch.PollOffset+1, 10)}, "timeout": {"10"}}
	endpoint := s.telegramEndpoint(ch, "getUpdates") + "?" + query.Encode()
	var result struct {
		OK     bool             `json:"ok"`
		Result []telegramUpdate `json:"result"`
	}
	if err := s.requestJSON(ctx, ch.OwnerID, http.MethodGet, endpoint, "", nil, &result); err != nil {
		return err
	}
	if !result.OK {
		return errors.New("getUpdates was rejected by Telegram")
	}
	if len(result.Result) == 0 {
		return nil
	}
	slices.SortFunc(result.Result, func(a, b telegramUpdate) int { return cmp.Compare(a.ID, b.ID) })
	return s.consumeUpdates(ctx, ch, result.Result)
}

func (s *Service) consumeUpdates(ctx context.Context, polled pinagent.ChatOpsChannel, updates []telegramUpdate) error {
	release, err := s.mutations.Acquire(ctx, polled.ID, false)
	if err != nil {
		return err
	}
	defer release()
	ch, err := s.Get(ctx, polled.OwnerID, polled.PinAgentID, polled.ID)
	if err != nil || !canPoll(ch) || ch.BotToken != polled.BotToken {
		return err
	}

	previous := ch.PollOffset
	var submitErr error
	for _, update := range updates {
		if update.ID <= ch.PollOffset {
			continue
		}
		if submitErr = s.handleInbound(ctx, ch, update.inbound()); submitErr != nil {
			break
		}
		ch.PollOffset = update.ID
	}
	if ch.PollOffset == previous {
		return submitErr
	}
	// Save acknowledged updates even if shutdown interrupted a later submission.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err = s.Channels.UpdateChatOpsChannel(saveCtx, ch)
	return errors.Join(submitErr, err)
}
